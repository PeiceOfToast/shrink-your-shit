// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
	"github.com/PeiceOfToast/shrink-your-shit/internal/sizes"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// maxTries is how many failed tries a job gets before it is failed (L-Q-3).
const maxTries = 3

// retryWaits[i] is how long a job waits after its try i+1 failed: 5 minutes, then 30 (L-Q-3).
var retryWaits = []time.Duration{5 * time.Minute, 30 * time.Minute}

// usedUpTries is what a job says when its last automatic try failed. The sentence a may-pass failure
// carries says the file will be tried again, which is no longer true (S3-6a); a manual retry is what is
// left, and Retry is offered for this case.
const usedUpTries = "The automatic tries are used up. Press Retry to try the file again."

// cancelledReason is what a cancelled job's row says. A job cancelled while it waited for another try would
// otherwise keep that try's failure and its "will be tried again" promise; the failed attempt stays in its
// row and the job's history, not as the current reason (field test finding 5).
const cancelledReason = "Stopped before it finished."

// claimRaces bounds how often Claim re-picks after losing a race before it gives up for this call.
const claimRaces = 16

// Queue is the one owner of jobs. Every change goes through a verb here, and every verb emits its History event
// after the commit, never inside the transaction.
type Queue struct {
	db    *store.DB
	bus   *events.Bus
	clock func() time.Time
	// left is the sentence each waiting job shows because a worker left it for a faster peer (speed.go). It is kept in
	// memory: a claim writes it, the job's own claim clears it, and a restart starts it empty.
	leftMu sync.Mutex
	left   map[int64]string
	// finishing is the lease each job's finish has started under, kept in memory: a finish that has started is not
	// put back by a removal of its worker (#1089 N1). finishMu makes the start of a finish and a removal's release of a
	// job each happen whole, so a job is either marked first (the removal leaves it) or released first (the finish's
	// renewal is refused).
	finishMu  sync.Mutex
	finishing map[int64]string
}

// Options are what a Queue needs. Clock defaults to time.Now.
type Options struct {
	DB    *store.DB
	Bus   *events.Bus
	Clock func() time.Time
}

// New returns the queue over db. Events go to bus.
func New(o Options) *Queue {
	clock := o.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Queue{db: o.DB, bus: o.Bus, clock: clock}
}

func (q *Queue) now() time.Time { return q.clock().UTC() }

// Enqueue puts a file on the queue as waiting. A file that already has an open job gets that job back with
// alreadyOpen true and no new row. A paused or missing library gets ErrLibraryUnavailable and no row.
// workflowRev is the workflow's published revision at this moment: the job keeps it, so a later publish
// does not change what this job runs.
//
// TODO(L-SCAN-5): refuse a workflow that is not published. The workflows table comes in stage 2.
func (q *Queue) Enqueue(ctx context.Context, fileID, libraryID, workflowID int64, workflowRev int, path, by string) (int64, bool, error) {
	var id int64
	open := false
	now := q.now()
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRow(
			`SELECT id FROM jobs WHERE file_id = ? AND state IN (`+marks(len(openStates))+`)`,
			append([]any{fileID}, stateArgs(openStates)...)...,
		).Scan(&id)
		if err == nil {
			open = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var rev any // NULL when the caller could not name one
		if workflowRev > 0 {
			rev = workflowRev
		}
		res, err := tx.Exec(`
			INSERT INTO jobs (file_id, library_id, workflow_id, workflow_rev, path, state, queued_at, queued_by)
			SELECT ?, ?, ?, ?, ?, 'waiting', ?, ?
			WHERE EXISTS (SELECT 1 FROM libraries WHERE id = ? AND paused = 0 AND share_paused = 0)`,
			fileID, libraryID, workflowID, rev, path, ms(now), by, libraryID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrLibraryUnavailable
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return 0, false, err
	}
	if !open {
		if err := q.emit(events.KindQueued, events.LevelInfo, id, 0, libraryID, "enqueued", "queued"); err != nil {
			return id, false, err
		}
	}
	return id, open, nil
}

// Order is the queueOrder setting: which waiting job the next claim takes once top jobs are done.
type Order string

const (
	OrderNewest   Order = "newest"
	OrderOldest   Order = "oldest"
	OrderLargest  Order = "largest"
	OrderSmallest Order = "smallest"
)

// ClaimOptions narrow what a claim may take. Except holds job ids to skip. Libraries nil means every library, and
// an empty non-nil slice means none. Order "" means newest. LeaseID and LeaseUntil are written with the claim: a
// paired machine holds its job under a lease it renews, and an empty LeaseID is this process's own worker, whose
// job a restart recovers (Recover).
type ClaimOptions struct {
	Order      Order
	Except     []int64
	Libraries  []int64
	LeaseID    string
	LeaseUntil time.Time
	// Rung is the encoder family the claim was given: a paired machine's leases are handed out per family slot
	// (the encoders API doc), and the attempt records it so the next claim counts that family's running jobs.
	Rung string
	// Leave, when set, is asked about each candidate in queue order: true leaves the job for others (field test finding 1,
	// speed.go's rule). A claim asks about at most LookAhead candidates, then takes nothing this poll.
	Leave LeaveFunc
	// Registered says the claim is for a worker the workers table must still hold. The check is in the claim's own
	// write, so a removal that committed first leaves the claim with ErrWorkerGone rather than a job leased to a worker
	// that no longer exists.
	Registered bool
}

// ErrWorkerGone is a claim by a worker the server no longer has (it was removed while the claim was being made).
var ErrWorkerGone = errors.New("jobs: the worker is no longer registered")

// orderBy is the ORDER BY for a claim. top always comes first. Size ordering reads files.size through the job's
// file_id (the file's size as the library knows it), not size_before, which is the output's size.
func (o ClaimOptions) orderBy() (string, error) {
	switch o.Order {
	case "", OrderNewest:
		return "top DESC, queued_at DESC, id DESC", nil
	case OrderOldest:
		return "top DESC, queued_at ASC, id ASC", nil
	case OrderLargest:
		return "top DESC, " + fileSize + " DESC, queued_at ASC, id ASC", nil
	case OrderSmallest:
		return "top DESC, " + fileSize + " ASC, queued_at ASC, id ASC", nil
	}
	return "", fmt.Errorf("jobs: unknown queue order %q", o.Order)
}

// fileSize is the size of the job's file, read from files. A file the library has not recorded sorts as 0.
const fileSize = `COALESCE((SELECT f.size FROM files f WHERE f.id = jobs.file_id), 0)`

// Claim gives workerID the next job it may run, or returns nil when none is ready. The pick reads the queue; the
// change itself is one guarded move, so when two claimers pick the same job only one wins and the other re-picks.
func (q *Queue) Claim(ctx context.Context, workerID string, opts ClaimOptions) (*Job, error) {
	order, err := opts.orderBy()
	if err != nil {
		return nil, err
	}
	var leave Leaver
	if opts.Leave != nil {
		leave = opts.Leave(ctx)
	}
	var left []int64
	races := 0
	for races < claimRaces {
		cand := opts
		cand.Except = append(append([]int64(nil), opts.Except...), left...)
		id, ok, err := q.nextCandidate(ctx, cand, order)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		if leave != nil {
			c, err := q.candidate(ctx, id)
			if err != nil {
				return nil, err
			}
			if why := leave(c); why != "" {
				q.setLeft(id, why)
				left = append(left, id)
				if len(left) >= LookAhead {
					return nil, nil
				}
				continue
			}
		}
		var attempt int
		now := q.now()
		err = q.db.Tx(ctx, func(tx *sql.Tx) error {
			if opts.Registered {
				var n int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM workers WHERE id = ?`, workerID).Scan(&n); err != nil {
					return err
				}
				if n == 0 {
					return ErrWorkerGone
				}
			}
			if err := move(tx, id, verbClaim, Running, change{
				// top is used up by the claim: it puts this job first once, and a retry of it later
				// starts in its turn again. The previous attempt's ending goes with it, as Retry and
				// Run again clear it: a running retry must not show the last try's reason, or have its
				// steps marked failed by the step that failed last time.
				set: `, started_at = ?, worker_id = ?, attempt = attempt + 1, top = 0,
					lease_id = ?, lease_until = ?,
					reason = NULL, failure_code = NULL, failed_step = NULL, next_action = NULL`,
				args: []any{ms(now), workerID, nz(opts.LeaseID), leaseUntilArg(opts)},
				// The library is asked again in the guarded move: a share that dropped between the
				// pick and the claim leaves its job waiting (S3-7).
				cond: ` AND library_id IN (SELECT id FROM libraries WHERE paused = 0 AND share_paused = 0)`,
			}); err != nil {
				return err
			}
			if err := tx.QueryRow(`SELECT attempt FROM jobs WHERE id = ?`, id).Scan(&attempt); err != nil {
				return err
			}
			_, err := tx.Exec(
				`INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at) VALUES (?, ?, ?, ?, ?)`,
				id, attempt, workerID, opts.Rung, ms(now))
			return err
		})
		var changed *ErrChangedSince
		if errors.As(err, &changed) {
			races++ // another claimer took it first; pick again
			continue
		}
		if err != nil {
			return nil, err
		}
		q.clearLeft(id)
		job, err := q.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := q.emit(events.KindPicked, events.LevelInfo, id, attempt, job.LibraryID, workerID, "picked"); err != nil {
			// The job is already running: returning the error would leave a job nobody holds until
			// the next start's Recover picks it up. The history line is missing; the run is not.
			slog.Error("jobs: picked event not emitted", "job", id, "worker", workerID, "error", err)
		}
		return &job, nil
	}
	return nil, fmt.Errorf("jobs: claim lost %d races in a row", claimRaces)
}

// RunningRungs is how many jobs this worker is running on each encoder family, from the family each claim
// recorded on its attempt. A worker that predates the family on the lease (or the built-in one) counts under "".
func (q *Queue) RunningRungs(ctx context.Context, workerID string) (map[string]int, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT a.rung, COUNT(*) FROM job_attempts a
		JOIN jobs j ON j.id = a.job_id
		WHERE a.worker_id = ? AND a.finished_at IS NULL AND j.state = 'running'
		GROUP BY a.rung`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := map[string]int{}
	for rows.Next() {
		var family string
		var n int
		if err := rows.Scan(&family, &n); err != nil {
			return nil, err
		}
		running[family] = n
	}
	return running, rows.Err()
}

// BeginFinish is RenewLease for a finish that is about to commit or record: it also marks the job as finishing under
// this lease, so a removal of the worker leaves the job to that finish. The renewal and the mark are one step under
// finishMu. EndFinish clears the mark when the finish returns.
func (q *Queue) BeginFinish(ctx context.Context, id int64, attempt int, leaseID string, until time.Time) error {
	q.finishMu.Lock()
	defer q.finishMu.Unlock()
	if err := q.RenewLease(ctx, id, attempt, leaseID, until); err != nil {
		return err
	}
	if q.finishing == nil {
		q.finishing = map[int64]string{}
	}
	q.finishing[id] = leaseID
	return nil
}

// EndFinish clears the finishing mark of a job whose finish under leaseID has returned.
func (q *Queue) EndFinish(id int64, leaseID string) {
	q.finishMu.Lock()
	defer q.finishMu.Unlock()
	if q.finishing[id] == leaseID {
		delete(q.finishing, id)
	}
}

// RenewLease extends the lease id holds on the running job's attempt. It answers ErrLeaseGone when the job is no
// longer running under that attempt and lease, or when the lease had already run out: a renew that arrives late
// must not take back a hold the sweep is about to release. A call on a lease taken back is refused the same way,
// so the worker stops and reports nothing (L-REM-3).
func (q *Queue) RenewLease(ctx context.Context, id int64, attempt int, leaseID string, until time.Time) error {
	if leaseID == "" {
		return ErrLeaseGone
	}
	n := 0
	now := q.now()
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE jobs SET lease_until = ?
			WHERE id = ? AND state = ? AND attempt = ? AND lease_id = ? AND lease_until > ?`,
			ms(until), id, string(Running), attempt, leaseID, ms(now))
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		n = int(affected)
		return err
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLeaseGone
	}
	return nil
}

// nextCandidate is the first job a claim may take, read outside the write transaction. A waiting job is always
// eligible; a retry_wait job only once its next_try_at has passed. Paused libraries and except ids are skipped.
func (q *Queue) nextCandidate(ctx context.Context, opts ClaimOptions, order string) (int64, bool, error) {
	conds := []string{
		`(state = 'waiting' OR (state = 'retry_wait' AND next_try_at <= ?))`,
		// A share-paused library takes no job either: its files are on a mount that is not there
		// (S3-7). The jobs stay waiting and are claimed once the share is back.
		`library_id IN (SELECT id FROM libraries WHERE paused = 0 AND share_paused = 0)`,
	}
	args := []any{ms(q.now())}
	if opts.Libraries != nil {
		if len(opts.Libraries) == 0 {
			return 0, false, nil
		}
		conds = append(conds, `library_id IN (`+marks(len(opts.Libraries))+`)`)
		for _, l := range opts.Libraries {
			args = append(args, l)
		}
	}
	if len(opts.Except) > 0 {
		conds = append(conds, `id NOT IN (`+marks(len(opts.Except))+`)`)
		for _, e := range opts.Except {
			args = append(args, e)
		}
	}
	q1 := `SELECT id FROM jobs WHERE `
	for i, c := range conds {
		if i > 0 {
			q1 += " AND "
		}
		q1 += c
	}
	q1 += " ORDER BY " + order + " LIMIT 1"

	var id int64
	err := q.db.Read().QueryRowContext(ctx, q1, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// Result is what a worker reports when an attempt ends.
type Result struct {
	Verdict Verdict
	// Outcome is set for done: "smaller", "bigger_kept", or "bigger_replaced" (a bigger result replaced on purpose).
	Outcome string
	// SkipReason is a short code for a skip; Reason is the sentence the person reads.
	SkipReason string
	Reason     string
	// Code is the failure's stable code ("encode.failed", "replace.record_unsettled"). It is kept next to
	// Reason's sentence, because a retry's decision and the job page's button need the code, not the words.
	Code       string
	FailedStep string
	NextAction string
	SizeBefore int64
	SizeAfter  int64
	OutputPath string
}

// Verdict is how an attempt ended.
type Verdict string

const (
	VerdictDone  Verdict = "done"
	VerdictSkip  Verdict = "skip"
	VerdictRetry Verdict = "retry"
	VerdictFail  Verdict = "fail"
)

// Finish ends attempt of job id with r. A skip is a skip and never a failure (L-Q-9). A retry counts a try and
// waits; the third try used up, or a fail, is failed. The attempt row is written once, and a second Finish on the
// same attempt is refused because the job has already left running.
func (q *Queue) Finish(ctx context.Context, id int64, attempt int, r Result) error {
	return q.finish(ctx, id, attempt, "", nil, r)
}

// FinishLeased is Finish for a paired machine, fenced on the lease it holds: a job the sweep took back answers
// ErrLeaseGone, and nothing it says is written. A finish answered lease_gone is expected, so the worker's loop
// carries on to its next claim (L-REM-3).
func (q *Queue) FinishLeased(ctx context.Context, id int64, attempt int, leaseID string, r Result) error {
	return q.finish(ctx, id, attempt, leaseID, nil, r)
}

func (q *Queue) finish(ctx context.Context, id int64, attempt int, leaseID string, fence *leaseFence, r Result) error {
	if err := r.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadResult, err)
	}
	cond := ` AND attempt = ?`
	condArgs := []any{attempt}
	if leaseID != "" {
		// A result that arrives after the lease ran out is not believed, even before the sweep has moved
		// the job: the run was gone too long to own it.
		cond += ` AND lease_id = ? AND lease_until > ?`
		condArgs = append(condArgs, leaseID, ms(q.now()))
	}
	if fence != nil {
		// A finish the sweep makes on a lease it listed as lapsed lands only while that lease is still lapsed: a renew
		// that extended it after the list leaves the job running.
		fc, fa := fence.cond()
		cond += fc
		condArgs = append(condArgs, fa...)
	}
	var libraryID int64
	var reason string
	var tries, newTries int
	var to State
	var nextTry *int64
	removed := false
	now := q.now()
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT tries, library_id FROM jobs WHERE id = ?`, id).Scan(&tries, &libraryID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		newTries = tries
		nextAction := r.NextAction
		var finishedAt any = ms(now)
		switch r.Verdict {
		case VerdictDone:
			to = Done
		case VerdictSkip:
			to = Skipped
		case VerdictFail:
			to = Failed
		case VerdictRetry:
			newTries = tries + 1
			gone, err := libraryGone(tx, libraryID)
			if err != nil {
				return err
			}
			if gone {
				// The library was removed while this run went, so a retry_wait job would wait for a
				// try nothing claims. It ends cancelled, as Remove's own cancellations do.
				to = Cancelled
				removed = true
				nextAction = ""
			} else if newTries < maxTries {
				to = RetryWait
				wait := now.Add(retryWaits[newTries-1])
				nextTry = ptr(ms(wait))
				finishedAt = nil
				reason = fmt.Sprintf("try %d of %d failed; again after %s", newTries, maxTries, retryWaits[newTries-1])
			} else {
				to = Failed
				// The may-pass sentence says the file will be tried again; after the last try that is
				// no longer true, and what is left is a manual retry.
				nextAction = usedUpTries
			}
		}
		// A run that ended on a removed library is cancelled, not finished: the cancel verb is the
		// transition that reaches Cancelled, and none of the retry promises apply.
		verb := verbFinish
		attemptResult, reasonText := attemptOutcome(r), nz(r.Reason)
		if removed {
			verb = verbCancel
			attemptResult, reasonText = "cancelled", ""
		}
		if err := move(tx, id, verb, to, change{
			set: `, outcome = ?, failed_step = ?, reason = ?, failure_code = ?, next_action = ?, skip_reason = ?,
				size_before = ?, size_after = ?, output_path = ?, tries = ?, next_try_at = ?,
				finished_at = ?, worker_id = NULL, lease_id = NULL, lease_until = NULL`,
			args: []any{
				nz(r.Outcome), nz(r.FailedStep), reasonText, nz(r.Code), nz(nextAction), nz(r.SkipReason),
				nzInt(r.SizeBefore), nzInt(r.SizeAfter), nz(r.OutputPath), newTries, nullInt(nextTry), finishedAt,
			},
			cond:     cond,
			condArgs: condArgs,
		}); err != nil {
			return err
		}
		res, err := tx.Exec(`
			UPDATE job_attempts SET finished_at = ?, outcome = ?, size_before = ?, size_after = ?, output_path = ?, failure = ?
			WHERE job_id = ? AND attempt = ? AND finished_at IS NULL`,
			ms(now), attemptResult, nzInt(r.SizeBefore), nzInt(r.SizeAfter), nz(r.OutputPath), nz(r.Reason),
			id, attempt)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("jobs: attempt %d of job %d has no open row", attempt, id)
		}
		return nil
	})
	if err != nil {
		// The job left running under this attempt and lease: a sweep put it back, or a new claim took
		// it. A paired machine hears that as lease_gone, not as an internal failure.
		if leaseID != "" {
			var changed *ErrChangedSince
			if errors.As(err, &changed) || errors.Is(err, ErrNotFound) {
				return ErrLeaseGone
			}
		}
		return err
	}
	switch to {
	case RetryWait:
		return q.emit(events.KindRetry, events.LevelWarn, id, attempt, libraryID, reason, reason)
	case Done:
		// The message is the line a person reads, so it is the sentence the Summary shows, not the
		// stored outcome code; the code stays the event's reason. The Summary also counts the job's
		// warning lines, so the sentence ends with that count.
		_ = q.emit(events.KindDone, events.LevelInfo, id, attempt, libraryID, r.Outcome, doneSentence(r, q.countWarnings(ctx, id), q.leftInPlace(ctx, id, r)))
	case Skipped:
		_ = q.emit(events.KindSkipped, events.LevelInfo, id, attempt, libraryID, r.SkipReason, r.Reason)
	case Failed:
		_ = q.emit(events.KindFailed, events.LevelError, id, attempt, libraryID, r.FailedStep, r.Reason)
	case Cancelled:
		return q.emit(events.KindCancelled, events.LevelInfo, id, attempt, libraryID, "library removed", "library removed")
	}
	return nil
}

func (r Result) validate() error {
	switch r.Verdict {
	case VerdictDone:
		if r.Outcome != "smaller" && r.Outcome != "bigger_kept" && r.Outcome != "bigger_replaced" {
			return fmt.Errorf("jobs: done needs outcome smaller, bigger_kept or bigger_replaced, got %q", r.Outcome)
		}
	case VerdictSkip:
		if r.SkipReason == "" || r.Reason == "" {
			return errors.New("jobs: a skip needs a skip code and a reason")
		}
	case VerdictRetry, VerdictFail:
		if r.Reason == "" {
			return fmt.Errorf("jobs: %s needs a reason", r.Verdict)
		}
	default:
		return fmt.Errorf("jobs: unknown verdict %q", r.Verdict)
	}
	return nil
}

func attemptOutcome(r Result) string {
	if r.Verdict == VerdictDone {
		return r.Outcome
	}
	return string(r.Verdict)
}

// doneSentence is a done job's log line, in the words the Summary uses (ui/src/format/job.ts): the
// saving in percent and size, or that the bigger file was not kept and why, then the job's warning
// count. The outcome code is not a sentence, so it never becomes the line. leftInPlace is a result saved next to
// the original or in another folder: the original is still on disk, so nothing was freed or replaced.
func doneSentence(r Result, warnings int, leftInPlace bool) string {
	warn := ""
	if warnings > 0 {
		word := "warnings"
		if warnings == 1 {
			word = "warning"
		}
		warn = fmt.Sprintf(" · %d %s", warnings, word)
	}
	switch r.Outcome {
	case "smaller":
		if r.SizeBefore > 0 {
			freed := r.SizeBefore - r.SizeAfter
			pct := int(math.Round(float64(freed) * 100 / float64(r.SizeBefore)))
			if leftInPlace {
				return fmt.Sprintf("%d%% smaller · original left in place", pct) + warn
			}
			return fmt.Sprintf("%d%% smaller · %s freed", pct, sizes.Bytes(freed)) + warn
		}
		return "Smaller" + warn
	case "bigger_replaced":
		if r.SizeBefore > 0 && r.SizeAfter > r.SizeBefore {
			grew := r.SizeAfter - r.SizeBefore
			pct := int(math.Round(float64(grew) * 100 / float64(r.SizeBefore)))
			if leftInPlace {
				return fmt.Sprintf("%d%% bigger · original left in place", pct) + warn
			}
			return fmt.Sprintf("%d%% bigger · replaced anyway", pct) + warn
		}
		if leftInPlace {
			return "Bigger · original left in place" + warn
		}
		return "Replaced anyway" + warn
	case "bigger_kept":
		// The size rule keeps a result that is not smaller: the same size is said as the same size, and a growth
		// that rounds to 0% says it is under 1% rather than 0%.
		if r.SizeBefore > 0 && r.SizeAfter == r.SizeBefore {
			return "Same size · original kept" + warn
		}
		if r.SizeBefore > 0 && r.SizeAfter > r.SizeBefore {
			grew := r.SizeAfter - r.SizeBefore
			pct := int(math.Round(float64(grew) * 100 / float64(r.SizeBefore)))
			if pct == 0 {
				return "Less than 1% bigger · original kept" + warn
			}
			return fmt.Sprintf("%d%% bigger · original kept", pct) + warn
		}
		// A check kept the original: its reason is the part a person needs, so the line carries it.
		if r.Reason != "" {
			return "Original kept · " + r.Reason + warn
		}
		return "Original kept" + warn
	}
	return "Done" + warn
}

// leftInPlace is a done smaller or bigger_replaced job that did not replace its original in this run
// (safety.ReplacedSQL), as the jobs API's result.originalLeftInPlace says. A read that fails says false, so the line
// keeps its usual words.
func (q *Queue) leftInPlace(ctx context.Context, id int64, r Result) bool {
	if r.Outcome != "smaller" && r.Outcome != "bigger_replaced" {
		return false
	}
	var replaced int
	err := q.db.Read().QueryRowContext(ctx, `SELECT `+safety.ReplacedSQL("jobs")+` FROM jobs WHERE id = ?`, id).Scan(&replaced)
	return err == nil && replaced == 0
}

// countWarnings is how many warning lines the job has, the count the Summary shows: its countWarnings
// reads every KindWarning event of the job. An unreadable event store counts as none.
func (q *Queue) countWarnings(ctx context.Context, id int64) int {
	if q.bus == nil {
		return 0
	}
	// The warnings a run emits just before it ends may still be queued for the store; the count must
	// be the page's, which reads them once they are written.
	_ = q.bus.WaitJob(ctx, id)
	evs, _, err := q.bus.Query(ctx, events.Filter{JobID: id, Kind: events.KindWarning}, events.Page{Limit: 500})
	if err != nil {
		return 0
	}
	return len(evs)
}

// Requeue puts a running job back to waiting. It is not a try (L-Q-5). Startup recovery and a worker that lost its
// lease both use it. A job whose library was removed while it ran is cancelled instead of waited again: no claim
// can take it, since a job is claimed only through a library that exists (page 09 Remove, review-890 Finding 2).
func (q *Queue) Requeue(ctx context.Context, id int64, why string) error {
	return q.requeue(ctx, id, why, nil)
}

// leaseFence narrows a requeue, or a lease-lost cap's fail, to the job whose lease ran out, and no other: a renew
// between the sweep's read and its move leaves the job running under the worker that answered. lease, when set, is
// the lease the sweep listed; a job re-claimed under another lease since the list is left alone.
type leaseFence struct {
	until time.Time
	// lease, when set, names the one lease the sweep listed: a job that was re-claimed under another lease since the
	// list is never this finish's, even when that lease has also run out by the sweep's time.
	lease string
}

func (f *leaseFence) cond() (string, []any) {
	if f == nil {
		return "", nil
	}
	if f.lease != "" {
		return ` AND lease_id = ? AND lease_until <= ?`, []any{f.lease, ms(f.until)}
	}
	return ` AND lease_id IS NOT NULL AND lease_until <= ?`, []any{ms(f.until)}
}

func (q *Queue) requeue(ctx context.Context, id int64, why string, fence *leaseFence) error {
	cond, condArgs := fence.cond()
	return q.requeueWhere(ctx, id, why, cond, condArgs)
}

// releaseFence is the guard ReleaseWorker puts on each requeue: the job still runs under the worker and the lease the
// release listed, and its lease has not been extended past the release's window (a finish is holding it).
func releaseFence(workerID, leaseID string, until int64) (string, []any) {
	return ` AND worker_id = ? AND COALESCE(lease_id, '') = ? AND (lease_until IS NULL OR lease_until <= ?)`,
		[]any{workerID, leaseID, until}
}

// requeueWhere is requeue with the guard the caller built: the job moves only while cond holds.
func (q *Queue) requeueWhere(ctx context.Context, id int64, why string, cond string, condArgs []any) error {
	var libraryID int64
	var attempt int
	removed := false
	now := q.now()
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT attempt, library_id FROM jobs WHERE id = ?`, id).Scan(&attempt, &libraryID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		gone, err := libraryGone(tx, libraryID)
		if err != nil {
			return err
		}
		if gone {
			removed = true
			if err := move(tx, id, verbCancel, Cancelled, change{
				set:      ", finished_at = ?, worker_id = NULL, lease_id = NULL, lease_until = NULL",
				args:     []any{ms(now)},
				cond:     cond,
				condArgs: condArgs,
			}); err != nil {
				return err
			}
			// The attempt the job was running is over.
			_, err := tx.Exec(`
				UPDATE job_attempts SET finished_at = ?, outcome = 'cancelled'
				WHERE job_id = ? AND attempt = ? AND finished_at IS NULL`,
				ms(now), id, attempt)
			return err
		}
		if err := move(tx, id, verbRequeue, Waiting, change{
			set:      ", worker_id = NULL, started_at = NULL, lease_id = NULL, lease_until = NULL",
			cond:     cond,
			condArgs: condArgs,
		}); err != nil {
			return err
		}
		_, err = tx.Exec(`
			UPDATE job_attempts SET finished_at = ?, outcome = 'requeued', failure = ?
			WHERE job_id = ? AND attempt = ? AND finished_at IS NULL`,
			ms(now), nz(why), id, attempt)
		return err
	})
	if err != nil {
		return err
	}
	if removed {
		// The same History line Remove's cancellations write.
		return q.emit(events.KindCancelled, events.LevelInfo, id, attempt, libraryID, "library removed", "library removed")
	}
	return q.emit(events.KindRequeued, events.LevelInfo, id, attempt, libraryID, why, why)
}

// ExpiredLease is one job a sweep put back: its row, and the lease that lapsed. The lease names the folder a
// no-mount worker's parts wait in beside the job's source, so the sweep can remove what a vanished worker left.
type ExpiredLease struct {
	ID       int64
	Path     string
	LeaseID  string
	WorkerID string
	// Stopped is true when the job was ended (LeaseLostCap lease losses in a row) rather than put back to waiting.
	Stopped bool
}

// ExpireLeases puts every running job whose lease has run out back to waiting, exactly once: each requeue is
// guarded on the lease that lapsed, so two sweeps (a ticker and a worker's call) cannot move the same job twice,
// and a renew that lands first keeps it running. The attempt row is closed requeued and no try is counted
// (L-Q-5): the worker vanished, the file did nothing wrong. It answers the jobs that moved, for the one line the
// log carries and for the upload folders they may have left.
func (q *Queue) ExpireLeases(ctx context.Context, now time.Time, why string) ([]ExpiredLease, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT id, COALESCE(path, ''), lease_id, COALESCE(worker_id, '') FROM jobs
		WHERE state = ? AND lease_id IS NOT NULL AND lease_until <= ? ORDER BY id`, string(Running), ms(now))
	if err != nil {
		return nil, err
	}
	var expired []ExpiredLease
	for rows.Next() {
		var e ExpiredLease
		if err := rows.Scan(&e.ID, &e.Path, &e.LeaseID, &e.WorkerID); err != nil {
			rows.Close()
			return nil, err
		}
		expired = append(expired, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	moved := make([]ExpiredLease, 0, len(expired))
	for _, e := range expired {
		lost, err := q.leaseLostRun(ctx, e.ID, why)
		if err != nil {
			return moved, err
		}
		if lost+1 >= LeaseLostCap {
			// The worker has lost this job's lease LeaseLostCap times in a row without a result: the job ends with its
			// reason instead of going back to be lost again. The fail is fenced on the lease the sweep listed, so a job
			// renewed or re-claimed since the list is left running.
			if beforeLeaseFail != nil {
				beforeLeaseFail(e.ID)
			}
			err := q.failLeaseLost(ctx, e.ID, e.LeaseID, lost+1, now)
			var changed *ErrChangedSince
			if errors.As(err, &changed) || errors.Is(err, ErrLeaseGone) || errors.Is(err, ErrNotFound) {
				continue // moved or finished by another call
			}
			if err != nil {
				return moved, err
			}
			e.Stopped = true
			moved = append(moved, e)
			continue
		}
		err = q.requeue(ctx, e.ID, why, &leaseFence{until: now})
		var changed *ErrChangedSince
		if errors.As(err, &changed) {
			continue // renewed, or already moved by another sweep
		}
		if err != nil {
			return moved, err
		}
		moved = append(moved, e)
	}
	return moved, nil
}

// ReleaseWorker puts back the jobs a worker is running, as an expired lease would: the attempt closes requeued, no try
// is counted and the lease is cleared. The reason is not the lease's, so the jobs are not counted as lost leases. It
// answers the jobs that moved.
//
// A job whose lease runs past renewFor from now is being finished: a finish holds its lease for its commit, longer
// than a renew does. That job is left to its finish, so a commit that is placing its file is never put back under the
// file it replaces. The requeue is fenced the same way and on the worker and lease it listed, so a job another worker
// has since claimed is never this release's.
func (q *Queue) ReleaseWorker(ctx context.Context, workerID, why string, renewFor time.Duration) ([]ExpiredLease, error) {
	until := ms(q.now().Add(renewFor))
	rows, err := q.db.Read().QueryContext(ctx, `SELECT id, COALESCE(path, ''), COALESCE(lease_id, '') FROM jobs
		WHERE state = ? AND worker_id = ? AND (lease_until IS NULL OR lease_until <= ?) ORDER BY id`,
		string(Running), workerID, until)
	if err != nil {
		return nil, err
	}
	var held []ExpiredLease
	for rows.Next() {
		var e ExpiredLease
		if err := rows.Scan(&e.ID, &e.Path, &e.LeaseID); err != nil {
			rows.Close()
			return nil, err
		}
		e.WorkerID = workerID
		held = append(held, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	moved := make([]ExpiredLease, 0, len(held))
	for _, e := range held {
		// A job whose finish has started under this lease is left to that finish (see BeginFinish). The check and the
		// requeue are one step under finishMu, so a finish cannot start between them.
		cond, condArgs := releaseFence(workerID, e.LeaseID, until)
		q.finishMu.Lock()
		if q.finishing[e.ID] == e.LeaseID {
			q.finishMu.Unlock()
			continue
		}
		err := q.requeueWhere(ctx, e.ID, why, cond, condArgs)
		q.finishMu.Unlock()
		var changed *ErrChangedSince
		if errors.As(err, &changed) || errors.Is(err, ErrNotFound) {
			continue // finished, moved or claimed by another since the list
		}
		if err != nil {
			return moved, err
		}
		moved = append(moved, e)
	}
	return moved, nil
}

// LeaseLostCap is how many lease losses in a row a job takes before it ends failed rather than going back to waiting.
// A lost lease is a worker that stopped answering with no result; each one costs its lease (a minute) and the job is
// no nearer its result. Three in a row is a job no worker is finishing, so it ends with its reason (code
// worker.lease_lost), and a person presses Retry once the worker is fixed. One lost lease is not a verdict: a worker
// that lost its connection once still gets the job back.
const LeaseLostCap = 3

// beforeLeaseFail runs after the sweep lists a lapsed lease and before it ends the job for the cap. Tests set it to
// write a lease the list did not see; nothing in production sets it.
var beforeLeaseFail func(id int64)

// leaseLostRun is how many of a job's most recent closed attempts ended in a lease lost with this reason, one after
// another. The open attempt is the one being swept, so it is not counted.
func (q *Queue) leaseLostRun(ctx context.Context, id int64, why string) (int, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT COALESCE(outcome, ''), COALESCE(failure, '') FROM job_attempts
		WHERE job_id = ? AND finished_at IS NOT NULL ORDER BY attempt DESC`, id)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	run := 0
	for rows.Next() {
		var outcome, failure string
		if err := rows.Scan(&outcome, &failure); err != nil {
			return 0, err
		}
		if outcome != "requeued" || failure != why {
			break
		}
		run++
	}
	return run, rows.Err()
}

// failLeaseLost ends a job whose lease was lost for the n-th time in a row: failed, with the code and the sentence the
// person acts on. It finishes the attempt that is still open, under the attempt's number. The write is fenced on the
// lease the sweep listed as lapsed (lease) at its time (now): a job a stale sweep read, then saw re-claimed under a
// new lease, is refused rather than failed under that worker.
func (q *Queue) failLeaseLost(ctx context.Context, id int64, lease string, n int, now time.Time) error {
	var attempt int
	if err := q.db.Read().QueryRowContext(ctx, `SELECT attempt FROM jobs WHERE id = ?`, id).Scan(&attempt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return q.finish(ctx, id, attempt, "", &leaseFence{until: now, lease: lease}, Result{
		Verdict: VerdictFail, FailedStep: "worker", Code: "worker.lease_lost",
		Reason:     fmt.Sprintf("This job lost contact with its worker %d times in a row without a result, so it was stopped.", n),
		NextAction: "Check that the worker is running and can reach this server, then press Retry.",
	})
}

// libraryGone reports whether a job's library row is no longer there.
func libraryGone(tx *sql.Tx, id int64) (bool, error) {
	var one int64
	err := tx.QueryRow(`SELECT 1 FROM libraries WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

// CancelResult tells the caller what to stop. WorkerID and Attempt are set when the job was running; the worker
// stops its ffmpeg, the queue does not.
type CancelResult struct {
	WasRunning bool
	WorkerID   string
	Attempt    int
}

// Cancel moves a waiting, retry_wait or running job to cancelled.
func (q *Queue) Cancel(ctx context.Context, id int64) (CancelResult, error) {
	var res CancelResult
	var libraryID int64
	var state State
	now := q.now()
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(
			`SELECT state, COALESCE(worker_id, ''), attempt, library_id FROM jobs WHERE id = ?`, id,
		).Scan(&state, &res.WorkerID, &res.Attempt, &libraryID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := move(tx, id, verbCancel, Cancelled, change{
			// A job waiting for another try carries that try's failure and its promise to try again; a
			// cancelled job reads as cancelled instead. What failed stays in the attempt rows and history.
			set: `, finished_at = ?, worker_id = NULL, lease_id = NULL, lease_until = NULL,
				next_try_at = NULL, reason = ?, failure_code = NULL, failed_step = NULL, next_action = NULL`,
			args: []any{ms(now), cancelledReason},
		}); err != nil {
			return err
		}
		if state != Running {
			return nil
		}
		res.WasRunning = true
		_, err := tx.Exec(`
			UPDATE job_attempts SET finished_at = ?, outcome = 'cancelled'
			WHERE job_id = ? AND attempt = ? AND finished_at IS NULL`,
			ms(now), id, res.Attempt)
		return err
	})
	if err != nil {
		return CancelResult{}, err
	}
	// A job that left waiting keeps no "Left for" sentence: a retry queues it again as a new wait.
	q.clearLeft(id)
	return res, q.emit(events.KindCancelled, events.LevelInfo, id, res.Attempt, libraryID, "cancelled", "cancelled")
}

// CancelledWaiting is a job CancelledWaitingIn took out of the queue, kept for its History line.
type CancelledWaiting struct {
	ID      int64
	Attempt int
}

// CancelWaitingIn cancels every waiting or retry_wait job of one library inside tx and answers what it cancelled,
// leaving a running one alone: page 09's Remove and a folder change both cancel what has not started, while what is
// already converting finishes. The caller owns the transaction and writes the History lines once it commits
// (CancelledWaitingHistory), so a change to the library and its cancellations commit together.
func (q *Queue) CancelWaitingIn(tx *sql.Tx, libraryID int64) ([]CancelledWaiting, error) {
	now := q.now()
	rows, err := tx.Query(
		`SELECT id, attempt FROM jobs WHERE library_id = ? AND state IN (?, ?) ORDER BY id`,
		libraryID, string(Waiting), string(RetryWait))
	if err != nil {
		return nil, err
	}
	var cancelled []CancelledWaiting
	for rows.Next() {
		var c CancelledWaiting
		if err := rows.Scan(&c.ID, &c.Attempt); err != nil {
			rows.Close()
			return nil, err
		}
		cancelled = append(cancelled, c)
	}
	// The updates below need the transaction's connection back, and every row is read by now.
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range cancelled {
		// A retry_wait job here carries the failure it was waiting on; the cancelled row says cancelled, and
		// the failure stays in its attempt rows and the History line the caller writes.
		if err := move(tx, c.ID, verbCancel, Cancelled, change{
			set: `, finished_at = ?, worker_id = NULL, next_try_at = NULL, reason = ?,
				failure_code = NULL, failed_step = NULL, next_action = NULL`,
			args: []any{ms(now), cancelledReason},
		}); err != nil {
			return nil, err
		}
		// The caller's transaction carries this; a rolled-back cancel would lose only the sentence, which a claim re-makes.
		q.clearLeft(c.ID)
	}
	return cancelled, nil
}

// CancelledWaitingHistory writes each cancelled job's History line, in the caller's words for why.
func (q *Queue) CancelledWaitingHistory(cancelled []CancelledWaiting, libraryID int64, reason string) error {
	for _, c := range cancelled {
		if err := q.emit(events.KindCancelled, events.LevelInfo, c.ID, c.Attempt, libraryID, reason, reason); err != nil {
			return err
		}
	}
	return nil
}

// Retry puts a failed or cancelled job back to waiting on the same row. Its tries start again at zero, and the
// next claim makes a new attempt row. It is refused while the file has another open job, and for the failures a
// retry cannot help (see retryRefused).
//
// A manual retry pins the workflow's revision published when the person pressed Retry (rev, passed by the handler;
// 0 leaves the job unpinned, as a workflow with none published does). A person who fixed the workflow and pressed
// Retry expects the fix to be used (S3-6a), and a retry that kept the queued revision would repeat the broken
// workflow. The automatic retries behind the five and thirty minute waits keep the revision the job was queued with;
// they do not come through here.
func (q *Queue) Retry(ctx context.Context, id int64, rev int) error {
	var libraryID int64
	var attempt int
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		var fileID int64
		var failureCode string
		if err := tx.QueryRow(
			`SELECT file_id, library_id, attempt, COALESCE(failure_code, '') FROM jobs WHERE id = ?`, id,
		).Scan(&fileID, &libraryID, &attempt, &failureCode); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if message, refused := RetryRefused(failureCode); refused {
			return &ErrNotRetryable{Message: message}
		}
		gone, err := libraryGone(tx, libraryID)
		if err != nil {
			return err
		}
		if gone {
			// A job of a removed library would wait forever: nothing claims it (review-890 Finding 2).
			return &ErrNotRetryable{Message: "This job's library was removed, so it can't run again."}
		}
		var other int64
		err = tx.QueryRow(
			`SELECT id FROM jobs WHERE file_id = ? AND id <> ? AND state IN (`+marks(len(openStates))+`) LIMIT 1`,
			append([]any{fileID, id}, stateArgs(openStates)...)...,
		).Scan(&other)
		if err == nil {
			return &ErrFileBusy{JobID: other}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return move(tx, id, verbRetry, Waiting, change{
			// The old attempt's result goes with it: the page must not show the previous run's output
			// while the new attempt has not written one (L-Q-3).
			set: `, tries = 0, next_try_at = NULL, finished_at = NULL, outcome = NULL,
				failed_step = NULL, failure_code = NULL, reason = NULL, next_action = NULL, skip_reason = NULL,
				output_path = NULL, size_before = NULL, size_after = NULL, workflow_rev = ?, top = 0`,
			args: []any{pinOrNil(rev)},
		})
	})
	if err != nil {
		return err
	}
	return q.emit(events.KindQueued, events.LevelInfo, id, attempt, libraryID, "retry", "queued again")
}

// Top moves a waiting job first in the claim order (page 02: Move to the top). A running job cannot jump.
// A retry_wait job may: the page shows it as waiting, so the person can pick it, but it keeps its next try
// time, so "top" only puts it first once the wait is over. The claim clears top when it takes the job, so
// "top" lasts one turn in the queue.
func (q *Queue) Top(ctx context.Context, id int64) error {
	var state State
	err := q.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT state FROM jobs WHERE id = ?`, id).Scan(&state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		res, err := tx.Exec(
			`UPDATE jobs SET top = 1 WHERE id = ? AND state IN (?, ?)`,
			id, string(Waiting), string(RetryWait),
		)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return &ErrChangedSince{JobID: id, Verb: "top", State: state}
		}
		return nil
	})
	return err
}

// Recover runs at startup. Every running job this process held goes back to waiting as a requeue, which is not a
// try. A paired machine's job is left alone: its worker outlives this process, so only its own renew or the lease
// sweep may move it. The lease is what tells them apart — this process's claims carry none. sweep, when not nil,
// is called for each job first so safety can clean its staging. Jobs another actor has already moved are left
// alone.
func (q *Queue) Recover(ctx context.Context, sweep func(context.Context, Job) error) error {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT id FROM jobs WHERE state = ? AND lease_id IS NULL ORDER BY id`, string(Running))
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if sweep != nil {
			job, err := q.Get(ctx, id)
			if err != nil {
				return err
			}
			if err := sweep(ctx, job); err != nil {
				return err
			}
		}
		err := q.Requeue(ctx, id, "the app restarted while the job was running")
		var changed *ErrChangedSince
		if errors.As(err, &changed) {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// emit sends a History event. It runs after the commit that made the change.
func (q *Queue) emit(kind events.Kind, level events.Level, id int64, attempt int, libraryID int64, reason, message string) error {
	if q.bus == nil {
		return nil
	}
	// Every transition passes here after its commit, so it is also where the shell's counts move (live-events-api.md
	// v3): the summary frame asks the page to refetch them.
	q.bus.Changed(events.KindSummary, "")
	return q.bus.Emit(events.Event{
		JobID:     id,
		Attempt:   attempt,
		Level:     level,
		Kind:      kind,
		Source:    "jobs",
		LibraryID: strconv.FormatInt(libraryID, 10),
		Reason:    reason,
		Message:   message,
	})
}

// leaseUntilArg is the claim's lease end, or NULL for a claim that holds no lease (this process's worker).
func leaseUntilArg(opts ClaimOptions) any {
	if opts.LeaseID == "" {
		return nil
	}
	return ms(opts.LeaseUntil)
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

func ptr[T any](v T) *T { return &v }

// nz is a text value, or NULL when empty.
func nz(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nzInt is an integer value, or NULL when zero (zero means not measured).
func nzInt(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}
