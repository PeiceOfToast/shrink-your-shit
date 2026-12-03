// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// Page 10's Add worker: a pairing code and its command, the join request the other machine makes, the
// person's Allow or Deny, and Remove. The wire the other machine calls is worker_wire.go.

// pairingJSON is POST /workers/pairings, as types.ts shapes Pairing. command is the line the person
// runs on the other machine; plainHTTP says the code travels unencrypted, so the page can say so.
type pairingJSON struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expiresAt"`
	Command   string `json:"command"`
	PlainHTTP bool   `json:"plainHTTP"`
}

// joinRequestJSON is a request waiting for Allow or Deny, as types.ts shapes JoinRequest.
type joinRequestJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// remoteStore is the pairing tables: the one the program wired, or a store over the open database.
func (s *Server) remoteStore(rs *Deps) *remote.Store {
	if rs.Remote != nil {
		return rs.Remote
	}
	return remote.Open(rs.DB)
}

// createWorkerPairing makes the code the page shows.
func (s *Server) createWorkerPairing(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	p, err := s.remoteStore(rs).CreatePairing(r.Context())
	if err != nil {
		internalError(w)
		return
	}
	base := rs.JoinBase
	if base == "" {
		base = r.Host
	}
	writeJSON(w, http.StatusOK, pairingJSON{
		ID:        p.ID,
		Code:      p.Code,
		ExpiresAt: p.ExpiresAt.UTC().Format(time.RFC3339),
		Command:   remote.JoinCommand(base, p.Code),
		PlainHTTP: r.TLS == nil,
	})
}

// listJoinRequests is the requests waiting for the person, newest first.
func (s *Server) listJoinRequests(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	pending, err := s.remoteStore(rs).Pending(r.Context())
	if err != nil {
		internalError(w)
		return
	}
	out := make([]joinRequestJSON, 0, len(pending))
	for _, p := range pending {
		out = append(out, joinRequestJSON{ID: p.ID, Name: p.Name, Address: p.Address})
	}
	writeJSON(w, http.StatusOK, out)
}

// waitJoinRequest is page 10's wait on one pairing: it answers when the other machine asks to join,
// or 410 when the code ran out. The page calls it once, when the dialog opens.
func (s *Server) waitJoinRequest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	p, err := s.remoteStore(rs).WaitJoinRequest(r.Context(), r.PathValue("id"))
	if errors.Is(err, remote.ErrPairingExpired) {
		writeError(w, http.StatusGone, "pairing_expired", "The code has expired. Make a new one.", "", 0)
		return
	}
	if err != nil {
		if r.Context().Err() != nil {
			return // the page went away; nothing to answer
		}
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, joinRequestJSON{ID: p.ID, Name: p.Name, Address: p.Address})
}

// allowJoinRequest adds the worker, replaces the entry of a remote worker with the same name, and
// answers its list row, which is what the page navigates to.
func (s *Server) allowJoinRequest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	id, err := s.remoteStore(rs).Allow(ctx, r.PathValue("id"))
	if !s.pairingError(w, err) {
		return
	}
	wk, err := s.workerStore(rs).Get(ctx, id)
	if errors.Is(err, workers.ErrNotFound) {
		internalError(w)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	_ = rs.Events.Emit(events.Event{
		Level: events.LevelInfo, Kind: events.KindWorkerJoined, Code: "worker.joined",
		Source: "workers", WorkerID: wk.ID, Message: wk.Name + " joined.",
	})
	// Allow changes the pairing list and the workers list (live-events-api.md v4).
	s.changed(rs, events.KindPairingChanged, r.PathValue("id"))
	s.changed(rs, events.KindWorkerChanged, wk.ID)
	row, err := s.workerRow(ctx, rs, wk)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// denyJoinRequest says no; the other machine's poll learns it and stops.
func (s *Server) denyJoinRequest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	err := s.remoteStore(rs).Deny(r.Context(), r.PathValue("id"))
	if !s.pairingError(w, err) {
		return
	}
	// Deny changes the pairing list alone: no worker joined (live-events-api.md v4).
	s.changed(rs, events.KindPairingChanged, r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// removeWorker forgets a remote worker that is not heartbeating (page 10's Remove).
func (s *Server) removeWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	err := s.remoteStore(rs).Remove(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, remote.ErrWorkerNotFound):
		writeError(w, http.StatusNotFound, "worker_not_found", "That worker doesn't exist.", "", 0)
	case errors.Is(err, remote.ErrLocalWorker):
		writeError(w, http.StatusConflict, "local_worker", "This computer can't be removed.", "", 0)
	case errors.Is(err, remote.ErrOnline):
		writeError(w, http.StatusConflict, "online", "Stop the worker before you remove it.", "", 0)
	case err != nil:
		internalError(w)
	default:
		// Remove changes the workers list alone: no pairing request was answered (live-events-api.md v4).
		s.changed(rs, events.KindWorkerChanged, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}
}

// pairingError writes the answer to an Allow or Deny that did not happen. It reports whether the
// caller may carry on.
func (s *Server) pairingError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, remote.ErrRequestAnswered):
		writeError(w, http.StatusConflict, "join_request_answered", "That request was already answered.", "", 0)
	case errors.Is(err, remote.ErrJoinExpired):
		writeError(w, http.StatusGone, "join_request_expired", "That request ran out of time. Make a new code.", "", 0)
	case errors.Is(err, remote.ErrLocalWorker):
		writeError(w, http.StatusConflict, "local_worker", "That name belongs to this computer. Give the other machine another name.", "", 0)
	default:
		internalError(w)
	}
	return false
}

// workerPresence marks a remote worker offline after OfflineAfter without a hello, with the time it
// was last heard from. A worker that has never said hello has no time to show. known is false when
// the last-hello read failed: the caller cannot tell where the machine stands, so the presence loop
// keeps the state it last knew rather than reading the error as a machine that is online.
func (s *Server) workerPresence(ctx context.Context, rs *Deps, wk workers.Worker) (offline bool, since *string, known bool) {
	if wk.Local {
		return false, nil, true
	}
	last, ok, err := s.remoteStore(rs).Presence(ctx, wk.ID)
	if err != nil {
		return false, nil, false
	}
	if ok && rs.now().Sub(last) <= remote.OfflineAfter {
		return false, nil, true
	}
	if ok {
		at := last.UTC().Format(time.RFC3339)
		since = &at
	}
	return true, since, true
}
