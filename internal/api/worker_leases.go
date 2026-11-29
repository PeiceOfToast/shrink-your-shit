// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// The lease wire (/api/worker/v2/claim, renew, finish): a paired machine asks for a job, holds it under a lease
// it renews every remote.RenewEvery, and reports the result. A lease that runs out puts the job back to waiting
// exactly once, and a call on a lease taken back is refused, so a vanished worker's file is never lost and a late
// report is never believed (L-REM-3). Only the wire's own token reaches these calls; the browser's never does.

// claimWireJSON is the claim's answer: the job the worker may run, or null when there is none for it. A gate the
// worker cannot see (a pause, its hours, its libraries) is an empty answer rather than an error: the same call
// asks again on its next tick.
type claimWireJSON struct {
	Job *claimedJobWireJSON `json:"job"`
}

// claimedJobWireJSON is one job as the worker gets it: what it runs, the lease it must renew, and the library's
// two folders so its own path mapping can turn the server path into its own. Size, mtime and the workflow follow
// with the remote run (PR 3b).
type claimedJobWireJSON struct {
	ID         string             `json:"id"`
	Attempt    int                `json:"attempt"`
	LeaseID    string             `json:"leaseId"`
	LeaseUntil string             `json:"leaseUntil"`
	Path       string             `json:"path"`
	Library    claimedLibraryJSON `json:"library"`
}

// claimedLibraryJSON is the library a claimed job is in: its name, and the folder on each side of the mapping.
type claimedLibraryJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ServerPath string `json:"serverPath"`
	WorkerPath string `json:"workerPath"`
	Mode       string `json:"mode"`
}

// renewWireJSON is a renew: which job and lease, what the worker has to say, and how far the run has got. The
// events go in the job's log. Progress is accepted and not read yet: the stall watch that needs it is PR 5.
type renewWireJSON struct {
	ID       string            `json:"id"`
	Attempt  int               `json:"attempt"`
	LeaseID  string            `json:"leaseId"`
	Events   []workerEventJSON `json:"events,omitempty"`
	Progress any               `json:"progress,omitempty"`
}

// workerEventJSON is one line a worker reports: its level, a stable code, and the sentence the job page shows.
type workerEventJSON struct {
	Level   string `json:"level"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// finishWireJSON is the result of an attempt and the lines that ended with it.
type finishWireJSON struct {
	ID      string            `json:"id"`
	Attempt int               `json:"attempt"`
	LeaseID string            `json:"leaseId"`
	Result  workerResultJSON  `json:"result"`
	Events  []workerEventJSON `json:"events,omitempty"`
}

// workerResultJSON is jobs.Result as the worker sends it.
type workerResultJSON struct {
	Verdict    string `json:"verdict"`
	Outcome    string `json:"outcome,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Code       string `json:"code,omitempty"`
	FailedStep string `json:"failedStep,omitempty"`
	NextAction string `json:"nextAction,omitempty"`
	SkipReason string `json:"skipReason,omitempty"`
	SizeBefore int64  `json:"sizeBefore,omitempty"`
	SizeAfter  int64  `json:"sizeAfter,omitempty"`
	OutputPath string `json:"outputPath,omitempty"`
}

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
	if errors.Is(err, remote.ErrBadToken) {
		writeWorkerToken(w)
		return
	}
	if err != nil {
		internalError(w)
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
		if l.Test.State != remote.TestOK {
			continue
		}
		taken[l.LibraryID] = l
		ids = append(ids, l.LibraryID)
	}
	opts := jobs.ClaimOptions{Libraries: ids}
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
	now := rs.now()
	opts.LeaseID = remote.NewLeaseID()
	opts.LeaseUntil = now.Add(remote.LeaseFor)
	job, err := rs.Jobs.Claim(ctx, wk.ID, opts)
	if err != nil {
		internalError(w)
		return
	}
	if job == nil {
		writeJSON(w, http.StatusOK, claimWireJSON{})
		return
	}
	l := taken[job.LibraryID]
	writeJSON(w, http.StatusOK, claimWireJSON{Job: &claimedJobWireJSON{
		ID: strconv.FormatInt(job.ID, 10), Attempt: job.Attempt,
		LeaseID: opts.LeaseID, LeaseUntil: opts.LeaseUntil.UTC().Format(time.RFC3339),
		Path: job.Path,
		Library: claimedLibraryJSON{
			ID: strconv.FormatInt(l.LibraryID, 10), Name: l.Name,
			ServerPath: l.ServerPath, WorkerPath: l.WorkerPath, Mode: l.Mode,
		},
	}})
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
		if errors.Is(err, remote.ErrBadToken) {
			writeWorkerToken(w)
			return
		}
		internalError(w)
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
			writeLeaseGone(w)
			return
		}
		internalError(w)
		return
	}
	s.workerEvents(rs, jobID, attempt, in.Events)
	writeJSON(w, http.StatusOK, struct {
		LeaseUntil string `json:"leaseUntil"`
	}{until.UTC().Format(time.RFC3339)})
}

// workerFinish is POST /api/worker/v2/finish: the attempt's result, fenced on the lease. A job the sweep took back
// answers 409 lease_gone and stays waiting for a claim, so a late result is never written over the next run.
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
	if _, err := s.remoteStore(rs).Hello(ctx, token, workerProtocol(r)); err != nil {
		if errors.Is(err, remote.ErrBadToken) {
			writeWorkerToken(w)
			return
		}
		internalError(w)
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
	s.sweepLeases(ctx)
	res := jobs.Result{
		Verdict: jobs.Verdict(in.Result.Verdict), Outcome: in.Result.Outcome,
		SkipReason: in.Result.SkipReason, Reason: in.Result.Reason, Code: in.Result.Code,
		FailedStep: in.Result.FailedStep, NextAction: in.Result.NextAction,
		SizeBefore: in.Result.SizeBefore, SizeAfter: in.Result.SizeAfter, OutputPath: in.Result.OutputPath,
	}
	err := rs.Jobs.FinishLeased(ctx, jobID, attempt, in.LeaseID, res)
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
	s.workerEvents(rs, jobID, attempt, in.Events)
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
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

// workerEvents writes what the worker reported into the job's log. Each line is a note in the worker's own words,
// at the level it sent: the job page shows the run's own account beside the app's.
func (s *Server) workerEvents(rs *Deps, id int64, attempt int, in []workerEventJSON) {
	if rs.Events == nil {
		return
	}
	for _, e := range in {
		level := events.LevelInfo
		switch events.Level(e.Level) {
		case events.LevelDebug, events.LevelInfo, events.LevelWarn, events.LevelError:
			level = events.Level(e.Level)
		}
		_ = rs.Events.Emit(events.Event{
			JobID: id, Attempt: attempt, Level: level, Kind: events.KindNote, Source: "worker",
			Code: workerText(e.Code), Message: workerText(e.Message),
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
	n, err := rs.Jobs.ExpireLeases(ctx, rs.now(), leaseLostWhy)
	if err != nil || n == 0 {
		return
	}
	if rs.Events != nil {
		_ = rs.Events.Emit(events.Event{
			Level: events.LevelWarn, Kind: events.KindWarning, Source: "workers",
			Code: "worker.lease_expired", Message: leaseExpiredMessage(n),
		})
	}
}

// leaseExpiredMessage names how many files went back in one line.
func leaseExpiredMessage(n int) string {
	if n == 1 {
		return "1 file went back to the queue: its worker stopped answering."
	}
	return strconv.Itoa(n) + " files went back to the queue: their workers stopped answering."
}
