// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// pauseBody is the pause's body: finish lets the running files end (Pause), and false is Stop now.
type pauseBody struct {
	Finish bool `json:"finish"`
}

// pauseWorker answers POST /workers/{id}/pause: no new file starts; finish:false also stops the running one, and its
// job goes back to waiting. Only the worker this process runs can be paused.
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
	if !wk.Local || rs.Pauser == nil {
		writeError(w, http.StatusConflict, "worker_not_connected", "This worker is not connected, so it can't be paused from here.", "", 0)
		return
	}
	if err := rs.Pauser.Pause(r.Context(), body.Finish); err != nil {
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
	if !wk.Local || rs.Pauser == nil {
		writeError(w, http.StatusConflict, "worker_not_connected", "This worker is not connected, so it can't be resumed from here.", "", 0)
		return
	}
	if err := rs.Pauser.Resume(r.Context()); err != nil {
		internalError(w)
		return
	}
	s.changed(rs, events.KindWorkerChanged, wk.ID)
	s.writeWorkerRow(w, r, rs, wk)
}

// drainWorkers answers POST /workers/all/drain: every worker is paused, and its running files finish.
func (s *Server) drainWorkers(w http.ResponseWriter, r *http.Request) {
	s.allWorkers(w, r, true)
}

// startWorkers answers POST /workers/all/start: the pause for every worker is lifted.
func (s *Server) startWorkers(w http.ResponseWriter, r *http.Request) {
	s.allWorkers(w, r, false)
}

func (s *Server) allWorkers(w http.ResponseWriter, r *http.Request, pause bool) {
	rs := s.ready.Load()
	ctx := r.Context()
	if rs.Pauser == nil {
		writeError(w, http.StatusConflict, "worker_not_connected", "No worker is running in this process.", "", 0)
		return
	}
	var err error
	if pause {
		err = rs.Pauser.PauseAll(ctx, true)
	} else {
		err = rs.Pauser.StartAll(ctx)
	}
	if err != nil {
		internalError(w)
		return
	}
	list, err := s.workerStore(rs).List(ctx)
	if err != nil {
		internalError(w)
		return
	}
	out := make([]workerJSON, 0, len(list))
	for _, wk := range list {
		// Every worker's row moved: pause for all is one change per worker (live-events-api.md v4).
		s.changed(rs, events.KindWorkerChanged, wk.ID)
		row, err := s.workerRow(ctx, rs, wk)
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

// pauseState is what a worker row shows of its pause: only this process's worker has one.
func pauseState(rs *Deps, local bool) worker.Status {
	if !local || rs.Pauser == nil {
		return worker.Status{}
	}
	return rs.Pauser.Status()
}
