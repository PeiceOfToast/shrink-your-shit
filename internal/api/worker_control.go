// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// pauseBody is the pause's body: finish lets the running files end (Pause), and false is Stop now.
type pauseBody struct {
	Finish bool `json:"finish"`
}

// pauseWorker answers POST /workers/{id}/pause: no new file starts; finish:false also stops the running one, and its
// job goes back to waiting. A remote worker is paused here too: the same stored pause the claim gate reads, and Stop
// now puts its leased jobs back, which its next renew answers lease_gone.
func (s *Server) pauseWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	var body pauseBody
	if !decode(w, r, &body) {
		return
	}
	if wk.Local {
		if rs.Pauser == nil {
			writeError(w, http.StatusConflict, "worker_not_connected", "This worker is not connected, so it can't be paused from here.", "", 0)
			return
		}
		if err := rs.Pauser.Pause(r.Context(), body.Finish); err != nil {
			internalError(w)
			return
		}
	} else if !s.pauseRemote(r.Context(), rs, wk.ID, body.Finish) {
		internalError(w)
		return
	}
	s.changed(rs, events.KindWorkerChanged, wk.ID)
	s.writeWorkerRow(w, r, rs, wk)
}

// resumeWorker answers POST /workers/{id}/resume: the worker claims jobs again, unless a pause for all still holds it.
func (s *Server) resumeWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	if wk.Local {
		if rs.Pauser == nil {
			writeError(w, http.StatusConflict, "worker_not_connected", "This worker is not connected, so it can't be resumed from here.", "", 0)
			return
		}
		if err := rs.Pauser.Resume(r.Context()); err != nil {
			internalError(w)
			return
		}
	} else if !s.setFlag(r.Context(), rs, worker.PauseKey(wk.ID), false) {
		internalError(w)
		return
	}
	s.changed(rs, events.KindWorkerChanged, wk.ID)
	s.writeWorkerRow(w, r, rs, wk)
}

// pauseRemote pauses a paired worker: the stored pause its claim gate reads. Stop now (finish false) also puts each
// job it is running back to waiting, not a try; the job leaves the worker, so its next renew is answered lease_gone
// and the run stops itself. A job that finished between the read and its requeue has nothing to put back: the pause
// still answers, as the stall and expiry paths do.
func (s *Server) pauseRemote(ctx context.Context, rs *Deps, id string, finish bool) bool {
	if !s.setFlag(ctx, rs, worker.PauseKey(id), true) {
		return false
	}
	if finish {
		return true
	}
	ids, err := rs.Jobs.RunningIDsFor(ctx, id)
	if err != nil {
		return false
	}
	for _, jobID := range ids {
		if s.beforeStopRequeue != nil {
			// A test lands the job's own finish in this gap, where a real one lands.
			s.beforeStopRequeue()
		}
		if err := rs.Jobs.Requeue(ctx, jobID, worker.StopReason); err != nil {
			var changed *jobs.ErrChangedSince
			if !errors.As(err, &changed) {
				return false
			}
		}
	}
	return true
}

// setFlag stores a pause in settings, where both the claim gate and a worker row read it.
func (s *Server) setFlag(ctx context.Context, rs *Deps, key string, on bool) bool {
	return rs.DB != nil && settings.SetFlag(ctx, rs.DB, key, on) == nil
}

// drainWorkers answers POST /workers/all/drain: every worker is paused, and its running files finish.
func (s *Server) drainWorkers(w http.ResponseWriter, r *http.Request) {
	s.allWorkers(w, r, true)
}

// startWorkers answers POST /workers/all/start: the pause for every worker is lifted.
func (s *Server) startWorkers(w http.ResponseWriter, r *http.Request) {
	s.allWorkers(w, r, false)
}

// allWorkers pauses or starts every worker, this computer's and every paired one: the engine when this process runs
// one, and the stored flag the claim gate reads either way.
func (s *Server) allWorkers(w http.ResponseWriter, r *http.Request, pause bool) {
	rs := s.ready.Load()
	ctx := r.Context()
	switch {
	case rs.Pauser != nil && pause:
		if err := rs.Pauser.PauseAll(ctx, true); err != nil {
			internalError(w)
			return
		}
	case rs.Pauser != nil:
		if err := rs.Pauser.StartAll(ctx); err != nil {
			internalError(w)
			return
		}
	case !s.setFlag(ctx, rs, worker.AllKey, pause):
		internalError(w)
		return
	}
	list, err := s.workerStore(rs).List(ctx)
	if err != nil {
		internalError(w)
		return
	}
	withLibraries, err := s.remoteStore(rs).WorkersWithLibraries(ctx)
	if err != nil {
		internalError(w)
		return
	}
	out := make([]workerJSON, 0, len(list))
	for _, wk := range list {
		// Every worker's row moved: pause for all is one change per worker (live-events-api.md v4).
		s.changed(rs, events.KindWorkerChanged, wk.ID)
		row, err := s.workerRowWithLibraries(ctx, rs, wk, withLibraries)
		if err != nil {
			internalError(w)
			return
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

// writeWorkerRow answers with the worker's row after a change.
func (s *Server) writeWorkerRow(w http.ResponseWriter, r *http.Request, rs *Deps, wk workers.Worker) {
	row, err := s.workerRow(r.Context(), rs, wk)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// pauseState is what a worker row shows of its pause: this process's worker from the engine, and a paired machine
// from the stored flags its claim gate reads. Finishing counts the files a paused remote worker is still on.
func (s *Server) pauseState(ctx context.Context, rs *Deps, wk workers.Worker) (worker.Status, error) {
	if wk.Local && rs.Pauser != nil {
		return rs.Pauser.Status(), nil
	}
	st := worker.Status{}
	if rs.DB == nil {
		return st, nil
	}
	st.PausedGlobally = settings.Get(ctx, rs.DB, worker.AllKey, false)
	st.Paused = st.PausedGlobally || settings.Get(ctx, rs.DB, worker.PauseKey(wk.ID), false)
	if st.Paused && rs.Jobs != nil {
		ids, err := rs.Jobs.RunningIDsFor(ctx, wk.ID)
		if err != nil {
			return st, err
		}
		st.Finishing = len(ids)
	}
	return st, nil
}
