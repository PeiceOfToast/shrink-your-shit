// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/pathmap"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The lease wire (/api/worker/v2/claim, renew, finish): a paired machine asks for a job, holds it under a lease
// it renews every remote.RenewEvery, and reports the result. A lease that runs out puts the job back to waiting
// exactly once, and a call on a lease taken back is refused, so a vanished worker's file is never lost and a late
// report is never believed (L-REM-3). Only the wire's own token reaches these calls; the browser's never does.

// The wire shapes live in internal/remote: the paired machine reads the claim with the same types this server
// writes, so the two ends cannot drift apart.
type (
	claimWireJSON      = remote.ClaimAnswer
	claimedJobWireJSON = remote.ClaimedJob
	claimedLibraryJSON = remote.ClaimedLibrary
	renewWireJSON      = remote.RenewCall
	finishWireJSON     = remote.FinishCall
	workerResultJSON   = remote.Result
	workerEventJSON    = remote.Event
)

// workerClaim is POST /api/worker/v2/claim: the next job this machine may run, under a new lease. The worker's
// own pause, its hours and the libraries it takes are read here, on the server, as the person set them; a paused
// worker, one outside its hours, or one that takes no library gets no job. Only a mapping whose folder test passed
// may take one: page 10 does not use an unproven mapping, so a job in it would only be requeued.
func (s *Server) workerClaim(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	wk, err := s.remoteStore(rs).Hello(ctx, token, workerProtocol(r))
	if writeWorkerRefusal(w, err) {
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	s.sweepLeases(ctx)
	if !s.workerMayClaim(ctx, rs, wk.ID) {
		writeJSON(w, http.StatusOK, claimWireJSON{})
		return
	}
	libs, err := s.remoteStore(rs).Libraries(ctx, wk.ID)
	if err != nil {
		internalError(w)
		return
	}
	taken := make(map[int64]remote.WorkerLibrary, len(libs))
	ids := make([]int64, 0, len(libs))
	for _, l := range libs {
		// A library the machine does not see (no folder of its own) has no folder test to pass: its jobs come
		// over the wire, so the transfer itself proves the machine can run them. One with a folder is skipped
		// until its test passed. The Workers page reads the same rule, so its reason matches this claim path.
		if !l.Usable() {
			continue
		}
		taken[l.LibraryID] = l
		ids = append(ids, l.LibraryID)
	}
	opts := jobs.ClaimOptions{Libraries: ids, Registered: true}
	if rs.DB != nil {
		// The claim order is the page 11 setting, as this computer's own worker reads it. A value the page
		// would never save is newest rather than every claim failing.
		opts.Order = jobs.Order(settings.Get(ctx, rs.DB, "processing.queueOrder", string(jobs.OrderNewest)))
		switch opts.Order {
		case jobs.OrderNewest, jobs.OrderOldest, jobs.OrderLargest, jobs.OrderSmallest:
		default:
			opts.Order = jobs.OrderNewest
		}
	}
	// The family this job gets a place on (the encoders API doc): the first working family in the person's order
	// with a free slot, counted from the family each of this worker's running claims recorded. A worker whose
	// families are all off or full takes no job now, rather than a family the person gave no places to.
	wkRow, err := s.workerStore(rs).Get(ctx, wk.ID)
	if err != nil {
		internalError(w)
		return
	}
	running, err := rs.Jobs.RunningRungs(ctx, wk.ID)
	if err != nil {
		internalError(w)
		return
	}
	fams := workers.Resolve(wkRow.Encoders, wkRow.Report, wkRow.Slots)
	family, ok := workers.PickFamily(fams, running, "")
	if !ok {
		writeJSON(w, http.StatusOK, claimWireJSON{})
		return
	}
	now := rs.now()
	opts.LeaseID = remote.NewLeaseID()
	opts.LeaseUntil = now.Add(remote.LeaseFor)
	opts.Rung = family
	opts.Leave = func(ctx context.Context) jobs.Leaver { return s.leaveRule(ctx, rs, wkRow) }
	if s.beforeClaim != nil {
		s.beforeClaim()
	}
	job, err := rs.Jobs.Claim(ctx, wk.ID, opts)
	if errors.Is(err, jobs.ErrWorkerGone) {
		// Removed while this claim was being made: the same answer a later call gets.
		writeWorkerRefusal(w, remote.ErrWorkerRemoved)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if job == nil {
		writeJSON(w, http.StatusOK, claimWireJSON{})
		return
	}
	l := taken[job.LibraryID]
	run, err := s.claimRun(ctx, rs, job, l)
	if err != nil {
		if errors.Is(err, errClaimCannotRun) {
			// The machine can never run this one (its folder no longer matches the mapping, or the workflow is
			// gone), so it fails like the local worker's build failure rather than going round and round.
			s.failClaim(ctx, rs, job, opts.LeaseID, err)
			writeJSON(w, http.StatusOK, claimWireJSON{})
			return
		}
		internalError(w)
		return
	}
	answer := &claimedJobWireJSON{
		ID: strconv.FormatInt(job.ID, 10), Attempt: job.Attempt,
		LeaseID: opts.LeaseID, LeaseUntil: opts.LeaseUntil.UTC().Format(time.RFC3339),
		Path: run.path, Name: run.name,
		Library: claimedLibraryJSON{
			ID: strconv.FormatInt(l.LibraryID, 10), Name: l.Name,
			ServerPath: l.ServerPath, WorkerPath: l.WorkerPath, Mode: l.Mode,
		},
		Size: run.size, MTime: run.mtime, FileID: run.fileID,
		Workflow: remote.ClaimedWorkflow{ID: job.WorkflowID, Revision: run.rev, Flow: run.flow},
		Family:   family,
	}
	if run.noMount {
		answer.Transfer = &remote.Transfer{
			File:   remote.TransferFile(answer.ID, answer.Attempt, answer.LeaseID),
			Upload: remote.TransferUpload(answer.ID, answer.Attempt, answer.LeaseID),
		}
	}
	writeJSON(w, http.StatusOK, claimWireJSON{Job: answer})
}

// claimRun is what the machine has no database for: the source in its own folders, the scan's record of the file,
// and the published revision's flow. A job the machine could never run answers errClaimCannotRun, which says in one
// sentence why. A no-mount library gives the machine no path: the source and the result travel over the wire.
type claimRun struct {
	path    string
	name    string
	noMount bool
	size    int64
	mtime   int64
	fileID  string
	rev     int
	flow    flow.Flow
}

var errClaimCannotRun = errors.New("this job cannot run on a paired machine")

func (s *Server) claimRun(ctx context.Context, rs *Deps, job *jobs.Job, l remote.WorkerLibrary) (claimRun, error) {
	lib, err := rs.Catalog.GetLibrary(ctx, job.LibraryID)
	if errors.Is(err, library.ErrNotFound) {
		return claimRun{}, fmt.Errorf("%w: the library is no longer there", errClaimCannotRun)
	}
	if err != nil {
		return claimRun{}, err
	}
	f, err := rs.Catalog.File(ctx, job.FileID)
	if errors.Is(err, library.ErrNotFound) {
		return claimRun{}, fmt.Errorf("%w: the file is no longer in its library", errClaimCannotRun)
	}
	if err != nil {
		return claimRun{}, err
	}
	source := filepath.Join(lib.Path, filepath.FromSlash(f.RelPath))
	run := claimRun{name: filepath.Base(source), size: f.Size, mtime: f.MTime.UnixNano(), fileID: f.FileID}

	// A library with no folder on that machine moves the bytes over the wire: there is no path to translate, and
	// the claim carries the two calls that do it instead.
	if l.WorkerPath != "" {
		path, ok := pathmap.FromOurs(source, []pathmap.Mapping{{TheirPath: l.WorkerPath, OurPath: l.ServerPath}})
		if !ok {
			return claimRun{}, fmt.Errorf("%w: the library's folder is not the one this machine maps", errClaimCannotRun)
		}
		run.path = path
	} else {
		run.noMount = true
	}
	wf, err := rs.Workflows.Get(ctx, job.WorkflowID)
	if errors.Is(err, flow.ErrNotFound) {
		return claimRun{}, fmt.Errorf("%w: the workflow is no longer there", errClaimCannotRun)
	}
	if err != nil {
		return claimRun{}, err
	}
	// The revision the job was queued with, so a publish after it was queued does not change what it runs. A job
	// queued before the revision was recorded falls back to the current one, as the local worker does.
	rev := job.WorkflowRev
	if rev == 0 {
		rev = wf.CurrentRev
	}
	if rev == 0 {
		return claimRun{}, fmt.Errorf("%w: the workflow has no published revision", errClaimCannotRun)
	}
	r, err := rs.Workflows.Revision(ctx, job.WorkflowID, rev)
	if errors.Is(err, flow.ErrNotFound) {
		return claimRun{}, fmt.Errorf("%w: the revision it was queued with is no longer there", errClaimCannotRun)
	}
	if err != nil {
		return claimRun{}, err
	}
	// The same "my languages" rule a local run resolves before it plans (page 06).
	run.rev = rev
	run.flow = flow.ResolveMyLanguages(r.Flow, settings.Languages(ctx, rs.DB))
	return run, nil
}

// failClaim ends a job the machine can never run, with the local worker's build-failure words. A write that fails
// leaves the job to the lease sweep: the machine still gets no job.
func (s *Server) failClaim(ctx context.Context, rs *Deps, job *jobs.Job, leaseID string, why error) {
	reason := strings.TrimPrefix(why.Error(), errClaimCannotRun.Error()+": ")
	res := jobs.Result{
		Verdict: jobs.VerdictFail, Reason: "could not build the run: " + reason,
		Code: "worker.build_failed", FailedStep: "worker", NextAction: flow.NextWorker,
	}
	_ = rs.Jobs.FinishLeased(ctx, job.ID, job.Attempt, leaseID, res)
}

// workerMayClaim is the person's gates, read as they are stored: every worker's pause, then this worker's own,
// then its hours. A worker that fails any of them takes no new job; the call answers an empty claim.
func (s *Server) workerMayClaim(ctx context.Context, rs *Deps, id string) bool {
	if rs.DB != nil {
		if settings.Get(ctx, rs.DB, worker.AllKey, false) || settings.Get(ctx, rs.DB, worker.PauseKey(id), false) {
			return false
		}
	}
	wk, err := s.workerStore(rs).Get(ctx, id)
	if err != nil {
		return false
	}
	return wk.AllowsWork(rs.now())
}

// leaseProgress is one lease's run as the stall watch knows it: the position it last reported, and when that
// position last moved.
type leaseProgress struct {
	pos   remote.Progress
	moved time.Time
}

// stalledProgress judges a renew's progress (L-REM-5). The first position starts the clock; a different position
// moves it; the same position still there StallAfter later is a frozen encode. A renew with no progress is a run
// between encodes, and is not judged. Moving back counts as movement: a ladder that restarts a rung is working.
func (s *Server) stalledProgress(lease string, p *remote.Progress, now time.Time) bool {
	s.progMu.Lock()
	defer s.progMu.Unlock()
	if s.prog == nil {
		s.prog = map[string]leaseProgress{}
	}
	if p == nil {
		delete(s.prog, lease)
		return false
	}
	last, ok := s.prog[lease]
	if !ok || last.pos != *p {
		s.prog[lease] = leaseProgress{pos: *p, moved: now}
		return false
	}
	return now.Sub(last.moved) >= remote.StallAfter
}

// forgetProgress drops a lease's stall state: its run finished, was put back, or its lease expired.
func (s *Server) forgetProgress(lease string) {
	s.progMu.Lock()
	delete(s.prog, lease)
	s.progMu.Unlock()
}

// stallWhy is the line a frozen run's job carries when the stall watch puts it back.
func stallWhy() string {
	return fmt.Sprintf("Stopped: no progress for %s. The job went back to waiting.", remote.StallAfter)
}

// workerRenew is POST /api/worker/v2/renew: the worker extends its lease and says how the run is going. A renew on
// a lease taken back is 409 lease_gone before any of its events are written: a job that is no longer this
// worker's must not gain lines from a run the server has already put back.
func (s *Server) workerRenew(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	if _, err := s.remoteStore(rs).Hello(ctx, token, workerProtocol(r)); err != nil {
		if writeWorkerRefusal(w, err) {
			return
		}
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	var in renewWireJSON
	if !decode(w, r, &in) {
		return
	}
	jobID, attempt, ok := leaseTarget(w, in.ID, in.Attempt, in.LeaseID)
	if !ok {
		return
	}
	s.sweepLeases(ctx)
	until := rs.now().Add(remote.LeaseFor)
	if err := rs.Jobs.RenewLease(ctx, jobID, attempt, in.LeaseID, until); err != nil {
		if errors.Is(err, jobs.ErrLeaseGone) {
			s.forgetProgress(in.LeaseID)
			writeLeaseGone(w)
			return
		}
		internalError(w)
		return
	}
	// The stall watch: a run that says where it is, and where it was StallAfter ago, is frozen. The job goes back to
	// waiting and this renew answers lease_gone, which is how the worker stops the encode; its lines, like any run
	// the server put back, are not written.
	if s.stalledProgress(in.LeaseID, in.Progress, rs.now()) {
		if err := rs.Jobs.Requeue(ctx, jobID, stallWhy()); err != nil {
			var changed *jobs.ErrChangedSince
			if !errors.As(err, &changed) {
				internalError(w)
				return
			}
		}
		s.forgetProgress(in.LeaseID)
		writeLeaseGone(w)
		return
	}
	s.workerEvents(rs, jobID, attempt, in.Events)
	writeJSON(w, http.StatusOK, struct {
		LeaseUntil string `json:"leaseUntil"`
	}{until.UTC().Format(time.RFC3339)})
}

// commitTimeout bounds a staged file's commit. The wire's own bound, shared with the worker, whose finish call waits
// longer than it (review #1003 re-review).
const commitTimeout = remote.CommitTimeout

// uploadCommitTimeout bounds a no-mount commit. The server re-runs the whole result check on the uploaded file,
// reading it through and decoding it, so this commit can take far longer than moving a file on a shared folder.
const uploadCommitTimeout = remote.UploadCommitTimeout

// recordWait bounds writing a commit's result after the commit returns. It is created then, on its own, so a commit
// that used its whole bound still gets to record what it did: one bound for both left that result unrecorded and the
// job running under a lease it had already spent (review rw3b).
const recordWait = 10 * time.Second

// commitBound is the bound a finish's commit runs under.
func (s *Server) commitBound() time.Duration {
	if s.commitTimeout > 0 {
		return s.commitTimeout
	}
	return commitTimeout
}

// recordBound is the bound the result's own write runs under.
func (s *Server) recordBound() time.Duration {
	if s.recordWait > 0 {
		return s.recordWait
	}
	return recordWait
}

// recordCtx is the context a commit's result is written on: the server's own, for the caller may have hung up, and
// bounded on its own so the commit's bound does not come out of the write's.
func (s *Server) recordCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.recordBound())
}

// workerFinish is POST /api/worker/v2/finish: the attempt's result, fenced on the lease. A job the sweep took back
// answers 409 lease_gone and stays waiting for a claim, so a late result is never written over the next run. A
// stage-only run's result carries the file it left; the server commits that file here, under its own safety, before
// the result is written, so the log's lines and its done line read in the order the run went (L-REM-3).
func (s *Server) workerFinish(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	wk, err := s.remoteStore(rs).Hello(ctx, token, workerProtocol(r))
	if err != nil {
		if writeWorkerRefusal(w, err) {
			return
		}
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	var in finishWireJSON
	if !decode(w, r, &in) {
		return
	}
	jobID, attempt, ok := leaseTarget(w, in.ID, in.Attempt, in.LeaseID)
	if !ok {
		return
	}
	// The run is over: the stall watch has nothing left to judge, whatever the fence answers below.
	defer s.forgetProgress(in.LeaseID)
	s.sweepLeases(ctx)
	// A staged report is checked before the fence and the log: a report that does not describe a staging folder in
	// the job's library gains no lines and does not hold the job any longer, and it is answered as a bad request.
	var ci flow.CommitInput
	uploadFolder := ""
	staged := in.Result.Staged != nil
	if staged {
		// A bigger_replaced report is accepted too: the commit applies the size rule itself from the workflow's stored
		// revision, so a bigger file is placed only when that workflow replaces even a bigger result.
		if in.Result.Verdict != string(jobs.VerdictDone) ||
			(in.Result.Outcome != string(flow.OutcomeSmaller) && in.Result.Outcome != string(flow.OutcomeBiggerReplaced)) {
			writeError(w, http.StatusBadRequest, "invalid_request",
				"A staged file comes with a run that made nothing smaller, so it cannot be committed.", "staged", 0)
			return
		}
		if rs.Commit == nil {
			internalError(w)
			return
		}
		job, err := rs.Jobs.Get(ctx, jobID)
		if err != nil {
			internalError(w)
			return
		}
		if ci, uploadFolder, err = s.commitInput(ctx, rs, wk.ID, job, in.LeaseID, *in.Result.Staged); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error(), "staged", 0)
			return
		}
	}
	// The fence is taken here, before anything is written: a lease the sweep has taken back answers 409 and gains
	// no lines. A commit runs under this lease and may take its whole bound, and its result is written afterwards on
	// a bound of its own, so the lease is renewed to outlast both: a lease that ran out mid-commit would let the
	// sweep put the job back while the commit was placing its file, and the finish would then be refused
	// (lease_gone) after the original had already been replaced. A no-mount commit re-checks the uploaded file,
	// which can take much longer than a move, so it gets that longer bound.
	hold, bound := remote.LeaseFor+s.recordBound(), s.commitBound()
	if staged {
		hold += s.commitBound()
		if ci.NoMount {
			hold, bound = remote.LeaseFor+uploadCommitTimeout+s.recordBound(), uploadCommitTimeout
		}
	}
	until := rs.now().Add(hold)
	if err := rs.Jobs.BeginFinish(ctx, jobID, attempt, in.LeaseID, until); err != nil {
		if errors.Is(err, jobs.ErrLeaseGone) {
			s.forgetProgress(in.LeaseID)
			writeLeaseGone(w)
			return
		}
		internalError(w)
		return
	}
	// The job is marked as finishing from here to the finish's return, so a removal leaves it to this finish (#1089 N1).
	defer rs.Jobs.EndFinish(jobID, in.LeaseID)
	s.workerEvents(rs, jobID, attempt, in.Events)
	res := jobs.Result{
		Verdict: jobs.Verdict(in.Result.Verdict), Outcome: in.Result.Outcome,
		SkipReason: in.Result.SkipReason, Reason: in.Result.Reason, Code: in.Result.Code,
		FailedStep: in.Result.FailedStep, NextAction: in.Result.NextAction,
		SizeBefore: in.Result.SizeBefore, SizeAfter: in.Result.SizeAfter, OutputPath: in.Result.OutputPath,
	}
	if staged {
		// The commit moves files under a journal: a dropped connection must not abandon it halfway, so it runs on
		// the server's own context to its own end, on its own bound. The bound keeps a share that stopped answering
		// from holding the finish for ever; a no-mount commit also checks the uploaded file, so it gets the longer
		// one.
		commitCtx, cancelCommit := context.WithTimeout(context.WithoutCancel(ctx), bound)
		committed := rs.Commit(commitCtx, ci)
		cancelCommit()
		jr, end := worker.Settle(committed, false)
		if end == worker.EndRequeue {
			// The file waits (its share went): the job goes back without a try, as a local run would leave it. The
			// record has its own bound, created now, so a commit that used its whole one has not spent it.
			rec, cancelRec := s.recordCtx(ctx)
			err := rs.Jobs.Requeue(rec, jobID, committed.Reason)
			cancelRec()
			if err != nil {
				internalError(w)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				OK bool `json:"ok"`
			}{true})
			return
		}
		if end != worker.EndFinish {
			// The commit did not settle the job (its context ended): the lease lapses and the sweep puts it back once.
			internalError(w)
			return
		}
		res = jr
	}
	// The result is written on the server's own context, for the caller may have hung up, and on a bound created
	// now, so the commit's own bound does not come out of it.
	rec, cancelRec := s.recordCtx(ctx)
	defer cancelRec()
	err = rs.Jobs.FinishLeased(rec, jobID, attempt, in.LeaseID, res)
	switch {
	case errors.Is(err, jobs.ErrLeaseGone):
		writeLeaseGone(w)
		return
	case errors.Is(err, jobs.ErrBadResult):
		writeError(w, http.StatusBadRequest, "invalid_request", "The worker's result isn't one the queue can take.", "result", 0)
		return
	case err != nil:
		internalError(w)
		return
	}
	// A no-mount job's parts wait on this server's disk until the finish settles. Whatever the result was, they go
	// now: a partial or failed upload must not stay beside the library. A staged report's folder was the commit's
	// to remove already; removing it again is harmless.
	if uploadFolder == "" && !staged {
		uploadFolder = s.noMountFolder(ctx, rs, wk.ID, jobID, in.LeaseID)
	}
	if uploadFolder != "" {
		_ = os.RemoveAll(uploadFolder)
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

// noMountFolder is the folder a no-mount job's parts wait in on this server, or "" when this machine sees the
// library's disk, no longer maps it, or the row cannot be read. A finish sweeps it once the result is settled.
func (s *Server) noMountFolder(ctx context.Context, rs *Deps, workerID string, jobID int64, lease string) string {
	job, err := rs.Jobs.Get(ctx, jobID)
	if err != nil {
		return ""
	}
	lib, err := rs.Catalog.GetLibrary(ctx, job.LibraryID)
	if err != nil {
		return ""
	}
	libs, err := s.remoteStore(rs).Libraries(ctx, workerID)
	if err != nil {
		return ""
	}
	for _, l := range libs {
		if l.LibraryID != job.LibraryID {
			continue
		}
		if strings.TrimSpace(l.WorkerPath) != "" {
			return ""
		}
		f, err := rs.Catalog.File(ctx, job.FileID)
		if err != nil {
			return ""
		}
		return transferFolder(filepath.Join(lib.Path, filepath.FromSlash(f.RelPath)), job.ID, lease)
	}
	return ""
}

// commitInput maps a stage-only run's report back into this server's own folders and checks it describes a staging
// folder in the job's library, and nothing else. The machine's report decides what is committed only as far as
// these checks allow; the file itself is read again by Commit (proposal §3). A machine whose mapping has no folder
// does not see the library's disk: its parts came over the wire into the one folder the server chose for this job
// and lease, which this returns so the finish can sweep it (§3, "No mount").
func (s *Server) commitInput(ctx context.Context, rs *Deps, workerID string, job jobs.Job, lease string, w remote.StagedRun) (flow.CommitInput, string, error) {
	lib, err := rs.Catalog.GetLibrary(ctx, job.LibraryID)
	if err != nil {
		return flow.CommitInput{}, "", errors.New("The job's library is no longer there, so nothing was committed.")
	}
	libs, err := s.remoteStore(rs).Libraries(ctx, workerID)
	if err != nil {
		return flow.CommitInput{}, "", errors.New("This machine's library folders could not be read, so nothing was committed.")
	}
	var mapping pathmap.Mapping
	found := false
	for _, l := range libs {
		if l.LibraryID == job.LibraryID {
			mapping = pathmap.Mapping{TheirPath: l.WorkerPath, OurPath: l.ServerPath}
			found = true
			break
		}
	}
	if !found {
		return flow.CommitInput{}, "", errors.New("This machine no longer maps the job's library, so nothing was committed.")
	}
	f, err := rs.Catalog.File(ctx, job.FileID)
	if err != nil {
		return flow.CommitInput{}, "", errors.New("The job's file is no longer in its library, so nothing was committed.")
	}
	source := filepath.Join(lib.Path, filepath.FromSlash(f.RelPath))
	if w.Name == "" || w.Name != filepath.Base(w.Name) || strings.ContainsAny(w.Name, `/\`) {
		return flow.CommitInput{}, "", errors.New("The staged file's name is not a file name, so nothing was committed.")
	}
	// No folder on this machine's mapping is the no-mount library: the parts came over the wire, into the one
	// staging folder the server chose for this job and lease (proposal §3, "No mount"). A mounted report names its
	// own folder, and it must be a staging folder in the job's library.
	noMount := mapping.TheirPath == ""
	var folder, stagedPath string
	if noMount {
		if w.Folder != "" || w.Path != "" {
			return flow.CommitInput{}, "", errors.New("This machine does not see the library, so its report cannot name a folder.")
		}
		folder = transferFolder(source, job.ID, lease)
		stagedPath = filepath.Join(folder, "out"+filepath.Ext(source))
	} else {
		var ok bool
		folder, ok = pathmap.ToOurs(w.Folder, []pathmap.Mapping{mapping})
		if !ok || !fsx.Inside(folder, lib.Path) || !safety.JobStaging(filepath.Base(folder), job.ID) {
			return flow.CommitInput{}, "", errors.New("The staged file is not in this job's staging folder in its library, so nothing was committed.")
		}
		stagedPath = filepath.Join(folder, "out"+filepath.Ext(w.Name))
		if w.Path != "" {
			p, ok := pathmap.ToOurs(w.Path, []pathmap.Mapping{mapping})
			if !ok || p != stagedPath {
				return flow.CommitInput{}, "", errors.New("The staged file is not where the run puts one, so nothing was committed.")
			}
		}
	}
	// The commit renames this file into place: a link would be the link that was placed, pointing wherever the
	// machine chose, so only a regular file is taken. A file that is not there is left to Commit, which re-identifies
	// it and answers in its own words.
	if info, err := os.Lstat(stagedPath); err == nil && !info.Mode().IsRegular() {
		return flow.CommitInput{}, "", errors.New("The staged file is a link, not the run's own file, so nothing was committed.")
	}
	if !fsx.Inside(filepath.Join(filepath.Dir(folder), w.Name), lib.Path) {
		return flow.CommitInput{}, "", errors.New("The new file would go outside the job's library, so nothing was committed.")
	}
	for _, part := range w.Sidecars {
		if strings.ContainsAny(part.Part, `/\`) || part.Part == ".." {
			return flow.CommitInput{}, "", errors.New("A subtitle name is not a name, so nothing was committed.")
		}
	}
	uploadFolder := ""
	if noMount {
		uploadFolder = folder
	}
	rev := job.WorkflowRev
	if rev == 0 {
		if wf, err := rs.Workflows.Get(ctx, job.WorkflowID); err == nil {
			rev = wf.CurrentRev
		}
	}
	return flow.CommitInput{
		RunInput: flow.RunInput{
			JobID: job.ID, Attempt: job.Attempt, LibraryID: strconv.FormatInt(job.LibraryID, 10), WorkerID: workerID,
			WorkflowID: job.WorkflowID, Revision: rev,
			LibraryRoot: lib.Path, Source: source,
			OnShare: lib.ShareID != nil, SharePoint: lib.SharePoint,
			Size: f.Size, MTime: f.MTime, FileID: f.FileID,
		},
		Staged: flow.StagedRun{
			Folder: folder, Path: stagedPath, Name: w.Name,
			Ident: w.Ident, Sidecars: stagedParts(w.Sidecars), SizeBefore: w.SizeBefore, SizeAfter: w.SizeAfter,
		},
		NoMount: noMount,
	}, uploadFolder, nil
}

// stagedParts is the report's subtitles as the commit takes them.
func stagedParts(in []remote.StagedPart) []flow.StagedPart {
	if len(in) == 0 {
		return nil
	}
	out := make([]flow.StagedPart, len(in))
	for i, p := range in {
		out[i] = flow.StagedPart{Part: p.Part, Ident: p.Ident}
	}
	return out
}

// leaseTarget reads the job a wire call is about: a job id, the attempt and the lease the claim gave it. A call
// that names none of them is the page's bad request, not a lease that ran out.
func leaseTarget(w http.ResponseWriter, rawID string, attempt int, leaseID string) (int64, int, bool) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 || attempt < 1 || leaseID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "This call doesn't name the job this worker holds.", "", 0)
		return 0, 0, false
	}
	return id, attempt, true
}

// workerKinds are the kinds a worker's lines may carry: a run's own account, as it happened on that machine. The
// job's history and its outcome are the server's to write, so a worker that sent done, queued or failed would be
// editing the job's record; anything outside this set is stored as a note (review #1003, 2).
var workerKinds = map[events.Kind]bool{
	events.KindRunStart: true, events.KindRunEnd: true,
	events.KindStepStart: true, events.KindStepEnd: true,
	events.KindDecision: true, events.KindCommand: true, events.KindProbe: true,
	events.KindProgress: true, events.KindSize: true, events.KindVariable: true,
	events.KindMove: true, events.KindWarning: true, events.KindError: true, events.KindNote: true,
}

// workerTS is the time a worker's line is stored at: its own, when this server can believe it — within the last day,
// and up to a minute ahead so two clocks that disagree by a little still line up — and this server's otherwise.
func workerTS(now, ts time.Time) time.Time {
	if ts.IsZero() || ts.Before(now.Add(-24*time.Hour)) || ts.After(now.Add(time.Minute)) {
		return now
	}
	return ts
}

// workerEvents writes what the worker reported into the job's log: each line at its own kind and time, with the step
// it belongs to, so a remote job's log and steps read like a run on this machine's own.
func (s *Server) workerEvents(rs *Deps, id int64, attempt int, in []workerEventJSON) {
	if rs.Events == nil {
		return
	}
	now := rs.now()
	for _, e := range in {
		level := events.LevelInfo
		switch events.Level(e.Level) {
		case events.LevelDebug, events.LevelInfo, events.LevelWarn, events.LevelError:
			level = events.Level(e.Level)
		}
		kind := events.Kind(e.Kind)
		if !workerKinds[kind] {
			kind = events.KindNote
		}
		dur := e.DurationMS
		if dur < 0 {
			dur = 0
		}
		var progress *events.Progress
		if e.Progress != nil {
			p := *e.Progress
			p.Encoder = workerText(p.Encoder)
			progress = &p
		}
		// A probe's data is its side and the file summary the job page's Before and after table reads. It is the only
		// line whose data is kept; another kind's data is the worker's own and stays on its machine.
		var data map[string]any
		if kind == events.KindProbe {
			data = e.Data
		}
		_ = rs.Events.Emit(events.Event{
			JobID: id, Attempt: attempt, TS: workerTS(now, e.TS), Level: level, Kind: kind, Source: "worker",
			Progress: progress, Data: data,
			Code: workerText(e.Code), Message: workerText(e.Message),
			StepID: workerText(e.StepID), StepType: workerText(e.StepType), StepName: workerText(e.StepName),
			StepIndex: e.StepIndex, Port: workerText(e.Port), PortLabel: workerText(e.PortLabel), DurationMS: dur,
		})
	}
}

// writeLeaseGone is the one answer a call on a lease taken back gets: the worker stops its run and reports
// nothing, and its loop asks for the next job (L-REM-3).
func writeLeaseGone(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "lease_gone",
		"This job isn't yours any more. It went back to the queue, and another worker may have taken it.", "", 0)
}

// leaseLostWhy is the requeue's reason for a job whose worker stopped answering, and the attempt row's failure.
const leaseLostWhy = "its worker stopped answering"

// leaseSweepEvery is how often the app looks for leases that ran out. A worker's own calls sweep too, and so does
// every read of the Workers page; the tick is what moves them when the worker is gone and nobody is looking.
var leaseSweepEvery = 10 * time.Second

// RemoteLeasesLoop sweeps expired leases until ctx ends. A stop ends it like the share resume loop: it touches the
// store only through the sweep, which finishes before the next tick.
func (s *Server) RemoteLeasesLoop(ctx context.Context) {
	t := time.NewTicker(leaseSweepEvery)
	defer t.Stop()
	for {
		s.sweepLeases(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sweepLeases puts every job whose lease ran out back to waiting, and writes the one warn line page 10 promises:
// how many files went back. The jobs' own History lines are written by the requeue.
func (s *Server) sweepLeases(ctx context.Context) {
	rs := s.ready.Load()
	if rs == nil || rs.Jobs == nil {
		return
	}
	expired, err := rs.Jobs.ExpireLeases(ctx, rs.now(), leaseLostWhy)
	if err != nil || len(expired) == 0 {
		return
	}
	// A no-mount worker uploads into a folder beside the job's source, named for the lease. A worker that vanished
	// never says finish, so whatever it sent waits there until this sweep removes it.
	for _, e := range expired {
		s.forgetProgress(e.LeaseID)
		if e.Path == "" || !remote.IsLeaseID(e.LeaseID) {
			continue
		}
		_ = os.RemoveAll(transferFolder(e.Path, e.ID, e.LeaseID))
	}
	if rs.Events != nil {
		// One line per worker and kind, named as the Workers page names it: the lapsed files are counted per worker. A
		// job the cap ended is not one that went back to the queue, so it gets its own line.
		requeued, stopped := map[string]int{}, map[string]int{}
		var order []string
		for _, e := range expired {
			if requeued[e.WorkerID] == 0 && stopped[e.WorkerID] == 0 {
				order = append(order, e.WorkerID)
			}
			if e.Stopped {
				stopped[e.WorkerID]++
			} else {
				requeued[e.WorkerID]++
			}
		}
		for _, id := range order {
			if n := requeued[id]; n > 0 {
				_ = rs.Events.Emit(events.Event{
					Level: events.LevelWarn, Kind: events.KindWarning, Source: "workers",
					Code: "worker.lease_expired", Message: s.leaseExpiredMessage(ctx, rs, id, n),
				})
			}
			if n := stopped[id]; n > 0 {
				_ = rs.Events.Emit(events.Event{
					Level: events.LevelWarn, Kind: events.KindWarning, Source: "workers",
					Code: "worker.lease_stopped", Message: s.leaseStoppedMessage(ctx, rs, id, n),
				})
			}
		}
	}
}

// leaseStoppedMessage says, in one line, how many files a named worker ended by losing their lease LeaseLostCap times in
// a row: they are not back in the queue.
func (s *Server) leaseStoppedMessage(ctx context.Context, rs *Deps, workerID string, n int) string {
	name := s.workerName(ctx, rs, workerID)
	times := strconv.Itoa(jobs.LeaseLostCap) + " times in a row"
	if n == 1 {
		return name + ": 1 file was stopped: it lost contact with its worker " + times + "."
	}
	return name + ": " + strconv.Itoa(n) + " files were stopped: they lost contact with their worker " + times + "."
}

// leaseExpiredMessage says, in one line, how many files a named worker's lapse put back in the queue.
func (s *Server) leaseExpiredMessage(ctx context.Context, rs *Deps, workerID string, n int) string {
	name := s.workerName(ctx, rs, workerID)
	if n == 1 {
		return name + ": 1 file went back to the queue: its worker stopped answering."
	}
	return name + ": " + strconv.Itoa(n) + " files went back to the queue: its worker stopped answering."
}

// workerName is a worker's name as the Workers page shows it. A worker the store does not hold (removed, or never
// named) is called by its place in the log: "A worker", never its raw id.
func (s *Server) workerName(ctx context.Context, rs *Deps, id string) string {
	if id == "" {
		return "A worker"
	}
	wk, err := s.workerStore(rs).Get(ctx, id)
	if err != nil || wk.Name == "" {
		return "A worker"
	}
	return wk.Name
}
