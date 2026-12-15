// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// Job is one row of jobs. Text columns that may be NULL read as "".
type Job struct {
	ID         int64
	FileID     int64
	LibraryID  int64
	WorkflowID int64
	// WorkflowRev is the published revision the job was queued with. Jobs queued before it was
	// recorded carry 0; the worker then falls back to the workflow's current revision.
	WorkflowRev int
	Path        string
	State       State
	Top         bool
	QueuedAt    time.Time
	QueuedBy    string
	StartedAt   *time.Time
	FinishedAt  *time.Time
	NextTryAt   *time.Time
	WorkerID    string
	Attempt     int
	Tries       int
	SizeBefore  *int64
	SizeAfter   *int64
	Outcome     string
	// PutBack is true for a job whose swap was put back; PutBackAt is when the converted copy left.
	PutBack   bool
	PutBackAt *time.Time
	// Replaced is true for a job whose swap replaced its original (safety.ReplacedSQL); false for a next-to or
	// folder save, which left the original in place.
	Replaced   bool
	FailedStep string
	Reason     string
	// FailureCode is the stable code of the failure, next to its sentence (S3-6a): "encode.failed",
	// "replace.record_unsettled". It decides whether a retry is offered at all.
	FailureCode string
	NextAction  string
	SkipReason  string
	OutputPath  string
}

// Attempt is one row of job_attempts.
type Attempt struct {
	JobID      int64
	Number     int
	WorkerID   string
	StartedAt  time.Time
	FinishedAt *time.Time
	Outcome    string
	Failure    string
}

// ListFilter narrows List and Counts. Shown is one of the five UI states ("waiting", "running", "done", "failed",
// "skipped"), or "" for all of them; Counts ignores it. Cancelled jobs are never listed. PathSearch matches a
// substring of the path, ignoring ASCII case. LibraryID and WorkflowID are 0 for any. WorkerID is "" for any; a job
// matches the worker it ran or runs on, and a waiting or retrying job matches none. QueuedFrom (inclusive) and
// QueuedBefore (exclusive) bound queued_at; a zero time is no bound. BeforeID pages: only jobs with a smaller id.
// Limit 0 means 100, and the cap is 500.
type ListFilter struct {
	Shown        string
	LibraryID    int64
	WorkflowID   int64
	WorkerID     string
	QueuedFrom   time.Time
	QueuedBefore time.Time
	PathSearch   string
	BeforeID     int64
	Limit        int
}

// workerOfSQL is the worker a job ran or runs on: its latest attempt's worker, else the job row's own. It is the
// same rule the API's workerOf applies.
const workerOfSQL = `COALESCE(NULLIF((SELECT a.worker_id FROM job_attempts a WHERE a.job_id = jobs.id
	ORDER BY a.attempt DESC LIMIT 1), ''), NULLIF(jobs.worker_id, ''))`

// filterConds is the WHERE every list and count shares: the library, workflow, worker, queued-date and path
// filters. The caller adds the state and paging.
func filterConds(f ListFilter) ([]string, []any) {
	var conds []string
	var args []any
	if f.LibraryID != 0 {
		conds = append(conds, `library_id = ?`)
		args = append(args, f.LibraryID)
	}
	if f.WorkflowID != 0 {
		conds = append(conds, `workflow_id = ?`)
		args = append(args, f.WorkflowID)
	}
	if f.WorkerID != "" {
		conds = append(conds, `state NOT IN ('waiting', 'retry_wait') AND `+workerOfSQL+` = ?`)
		args = append(args, f.WorkerID)
	}
	if !f.QueuedFrom.IsZero() {
		conds = append(conds, `queued_at >= ?`)
		args = append(args, ms(f.QueuedFrom))
	}
	if !f.QueuedBefore.IsZero() {
		conds = append(conds, `queued_at < ?`)
		args = append(args, ms(f.QueuedBefore))
	}
	if f.PathSearch != "" {
		conds = append(conds, `instr(lower(path), lower(?)) > 0`)
		args = append(args, f.PathSearch)
	}
	return conds, args
}

var jobColumns = `id, file_id, library_id, workflow_id, COALESCE(workflow_rev, 0), path, state, top,
	queued_at, queued_by, started_at, finished_at, next_try_at, COALESCE(worker_id, ''), attempt, tries,
	size_before, size_after, COALESCE(outcome, ''), COALESCE(failed_step, ''), COALESCE(reason, ''),
	COALESCE(failure_code, ''), COALESCE(next_action, ''), COALESCE(skip_reason, ''), COALESCE(output_path, ''),
	` + safety.PutBackSQL("jobs.id") + ` AS put_back,
	(SELECT r.left_at FROM replace_journal r WHERE r.job_id = jobs.id AND r.state = 'rolled_back'
		AND r.id = (SELECT MAX(id) FROM replace_journal WHERE job_id = jobs.id)) AS put_back_at,
	` + safety.ReplacedSQL("jobs.id") + ` AS replaced`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanJob(r rowScanner) (Job, error) {
	var j Job
	var state string
	var top int
	var queuedAt int64
	var started, finished, nextTry, sizeBefore, sizeAfter, putBackAt sql.NullInt64
	var putBack, replaced int
	err := r.Scan(&j.ID, &j.FileID, &j.LibraryID, &j.WorkflowID, &j.WorkflowRev, &j.Path, &state, &top,
		&queuedAt, &j.QueuedBy, &started, &finished, &nextTry, &j.WorkerID, &j.Attempt, &j.Tries,
		&sizeBefore, &sizeAfter, &j.Outcome, &j.FailedStep, &j.Reason, &j.FailureCode,
		&j.NextAction, &j.SkipReason, &j.OutputPath, &putBack, &putBackAt, &replaced)
	if err != nil {
		return Job{}, err
	}
	j.State = State(state)
	j.Top = top != 0
	j.QueuedAt = fromMS(queuedAt)
	j.StartedAt = optTime(started)
	j.FinishedAt = optTime(finished)
	j.NextTryAt = optTime(nextTry)
	j.SizeBefore = optInt(sizeBefore)
	j.SizeAfter = optInt(sizeAfter)
	// PutBack is a job whose swap was put back (its latest journal row is rolled_back). PutBackAt is when the
	// converted copy left, nil when the journal has no time for it.
	j.PutBack = putBack == 1
	j.Replaced = replaced == 1
	if putBackAt.Valid {
		t := time.Unix(putBackAt.Int64, 0).UTC()
		j.PutBackAt = &t
	}
	return j, nil
}

func optTime(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := fromMS(n.Int64)
	return &t
}

func optInt(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

// SourceSize is the size of a job's file as the library recorded it. Its run writes the job's own size only when it
// ends, so a running job reads this. It is 0 when the library has not recorded the file.
func (q *Queue) SourceSize(ctx context.Context, id int64) (int64, error) {
	var size int64
	err := q.db.Read().QueryRowContext(ctx, `SELECT `+fileSize+` FROM jobs WHERE id = ?`, id).Scan(&size)
	if err == sql.ErrNoRows {
		return 0, ErrNotFound
	}
	return size, err
}

// Get returns job id.
func (q *Queue) Get(ctx context.Context, id int64) (Job, error) {
	j, err := scanJob(q.db.Read().QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return Job{}, ErrNotFound
	}
	return j, err
}

// RunningAllFor returns every job a worker is running now, in the order they began, so the Workers page lists them so.
func (q *Queue) RunningAllFor(ctx context.Context, workerID string) ([]Job, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE state = 'running' AND worker_id = ? ORDER BY started_at, id`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// RunningFor returns the job a worker is on now: the one it started most recently. nil means none.
func (q *Queue) RunningFor(ctx context.Context, workerID string) (*Job, error) {
	j, err := scanJob(q.db.Read().QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE state = 'running' AND worker_id = ?
		ORDER BY started_at DESC, id DESC LIMIT 1`, workerID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// RunningIDsFor returns every job a worker is on now, in id order: a worker with more than one slot may run more
// than one file at once, and Stop now puts each of them back.
func (q *Queue) RunningIDsFor(ctx context.Context, workerID string) ([]int64, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT id FROM jobs
		WHERE state = 'running' AND worker_id = ? ORDER BY id`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DoneSince counts the jobs a worker finished successfully since a moment: the Workers page's "Done
// today". The row clears its worker when it finishes, so the last attempt is the record of who ran it.
func (q *Queue) DoneSince(ctx context.Context, workerID string, since time.Time) (int, error) {
	var n int
	err := q.db.Read().QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT j.id) FROM jobs j
		JOIN job_attempts a ON a.job_id = j.id
		WHERE j.state = 'done' AND j.finished_at >= ? AND a.worker_id = ?`,
		ms(since), workerID).Scan(&n)
	return n, err
}

// List returns jobs newest first, by id.
func (q *Queue) List(ctx context.Context, f ListFilter) ([]Job, error) {
	conds, args, err := shownCond(f.Shown)
	if err != nil {
		return nil, err
	}
	fc, fa := filterConds(f)
	conds = append(conds, fc...)
	args = append(args, fa...)
	if f.BeforeID > 0 {
		conds = append(conds, `id < ?`)
		args = append(args, f.BeforeID)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	args = append(args, limit)

	q1 := `SELECT ` + jobColumns + ` FROM jobs WHERE `
	for i, c := range conds {
		if i > 0 {
			q1 += ` AND `
		}
		q1 += c
	}
	q1 += ` ORDER BY id DESC LIMIT ?`

	rows, err := q.db.Read().QueryContext(ctx, q1, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// shownCond is the WHERE for one list: "" is every job, waiting covers retry_wait too. Cancelled jobs are never
// shown. It returns the conditions and their arguments.
func shownCond(shown string) ([]string, []any, error) {
	conds := []string{`state <> 'cancelled'`}
	switch shown {
	case "":
		return conds, nil, nil
	case "waiting":
		return append(conds, `state IN ('waiting', 'retry_wait')`), nil, nil
	case "running", "done", "failed", "skipped":
		return append(conds, `state = ?`), []any{shown}, nil
	}
	return nil, nil, fmt.Errorf("jobs: unknown list state %q", shown)
}

// Counts returns how many jobs are in each inside state, under f's filters but not its state. Cancelled jobs are
// not counted.
func (q *Queue) Counts(ctx context.Context, f ListFilter) (map[State]int, error) {
	conds, args := filterConds(f)
	where := append([]string{`state <> 'cancelled'`}, conds...)
	rows, err := q.db.Read().QueryContext(ctx,
		`SELECT state, COUNT(*) FROM jobs WHERE `+strings.Join(where, " AND ")+` GROUP BY state`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[State]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[State(s)] = n
	}
	return out, rows.Err()
}

// Neighbours returns the ids of the list items just above and below job id in the list List shows for f (newest
// first): f's state and filters, not its paging. A missing neighbour is 0. It returns ErrNotFound when job id is
// not in that list.
func (q *Queue) Neighbours(ctx context.Context, id int64, f ListFilter) (prev, next int64, err error) {
	conds, args, err := shownCond(f.Shown)
	if err != nil {
		return 0, 0, err
	}
	fc, fa := filterConds(f)
	conds, args = append(conds, fc...), append(args, fa...)
	in := append(append([]string{}, conds...), `id = ?`)
	var found int64
	if err := q.db.Read().QueryRowContext(ctx, `SELECT id FROM jobs WHERE `+strings.Join(in, " AND "),
		append(append([]any{}, args...), id)...).Scan(&found); err != nil {
		if err == sql.ErrNoRows {
			return 0, 0, ErrNotFound
		}
		return 0, 0, err
	}
	// Above in the list is a larger id; below is a smaller one.
	above := append(append([]string{}, conds...), `id > ?`)
	below := append(append([]string{}, conds...), `id < ?`)
	if err := q.db.Read().QueryRowContext(ctx, `SELECT COALESCE(MIN(id), 0) FROM jobs WHERE `+strings.Join(above, " AND "),
		append(append([]any{}, args...), id)...).Scan(&prev); err != nil {
		return 0, 0, err
	}
	if err := q.db.Read().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM jobs WHERE `+strings.Join(below, " AND "),
		append(append([]any{}, args...), id)...).Scan(&next); err != nil {
		return 0, 0, err
	}
	return prev, next, nil
}

// Tally is the counts the shell's Summary and a library row show. Waiting counts retry_wait with
// waiting, as Shown does; cancelled jobs are left out, as in every list.
type Tally struct {
	Waiting int
	Running int
	Done    int
	Failed  int
	Skipped int
	// LastDoneAt is when the latest finished job was done, nil before the first.
	LastDoneAt *time.Time
	// Failed24h counts the jobs that failed in the last 24 hours by the queue's clock.
	Failed24h int
	// SavedBytes is the space the done jobs gave back, net: the file's size before minus the output's size, summed
	// over the smaller jobs and the bigger ones replaced anyway (their negative saving counts) that replaced their
	// original (safety.ReplacedSQL): a next-to or folder save left the original on disk and freed nothing. Summed over
	// the same jobs, BeforeBytes is the size before.
	SavedBytes  int64
	BeforeBytes int64
}

// Tally counts the jobs of one library, or of every library when libraryID is 0.
func (q *Queue) Tally(ctx context.Context, libraryID int64) (Tally, error) {
	where := `state <> 'cancelled'`
	var args []any
	if libraryID != 0 {
		where += ` AND library_id = ?`
		args = append(args, libraryID)
	}
	var t Tally
	var lastDone sql.NullInt64
	since := q.now().Add(-24 * time.Hour).UnixMilli()
	err := q.db.Read().QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN state IN ('waiting', 'retry_wait') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'running' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'done' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'skipped' THEN 1 ELSE 0 END), 0),
			MAX(CASE WHEN state = 'done' THEN finished_at END),
			COALESCE(SUM(CASE WHEN state = 'failed' AND finished_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'done' AND outcome IN ('smaller', 'bigger_replaced') AND `+safety.ReplacedSQL("jobs.id")+`
				THEN COALESCE(size_before, 0) - COALESCE(size_after, 0) ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN state = 'done' AND outcome IN ('smaller', 'bigger_replaced') AND `+safety.ReplacedSQL("jobs.id")+`
				THEN COALESCE(size_before, 0) ELSE 0 END), 0)
		FROM jobs WHERE `+where, append([]any{since}, args...)...).
		Scan(&t.Waiting, &t.Running, &t.Done, &t.Failed, &t.Skipped, &lastDone,
			&t.Failed24h, &t.SavedBytes, &t.BeforeBytes)
	if err != nil {
		return Tally{}, fmt.Errorf("count the jobs: %w", err)
	}
	t.LastDoneAt = optTime(lastDone)
	return t, nil
}

// Attempts returns the attempt rows of job id, oldest first.
func (q *Queue) Attempts(ctx context.Context, id int64) ([]Attempt, error) {
	rows, err := q.db.Read().QueryContext(ctx, `
		SELECT job_id, attempt, worker_id, started_at, finished_at, COALESCE(outcome, ''), COALESCE(failure, '')
		FROM job_attempts WHERE job_id = ? ORDER BY attempt`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attempt
	for rows.Next() {
		var a Attempt
		var started int64
		var finished sql.NullInt64
		if err := rows.Scan(&a.JobID, &a.Number, &a.WorkerID, &started, &finished, &a.Outcome, &a.Failure); err != nil {
			return nil, err
		}
		a.StartedAt = fromMS(started)
		a.FinishedAt = optTime(finished)
		out = append(out, a)
	}
	return out, rows.Err()
}
