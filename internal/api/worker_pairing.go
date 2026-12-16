// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// Page 10's Add worker: the command a machine runs to ask to join, the join requests it makes, the person's Allow or
// Deny, and Remove. A request needs no code. The wire the other machine calls is worker_wire.go.

// joinCommandJSON is GET /workers/join-command, as types.ts shapes JoinCommand: the line the person runs on the other
// machine, and whether the server is reached without TLS.
type joinCommandJSON struct {
	Command     string `json:"command"`     // the wget form, which works out of the box everywhere
	CurlCommand string `json:"curlCommand"` // the same line with curl
	PlainHTTP   bool   `json:"plainHTTP"`
}

// joinRequestJSON is a request waiting for Allow or Deny, as types.ts shapes JoinRequest. name is what the machine
// calls itself; hostname is the same for now.
type joinRequestJSON struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Address     string   `json:"address"`
	Hostname    string   `json:"hostname"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	Version     string   `json:"version"`
	Encoders    []string `json:"encoders"`
	RequestedAt string   `json:"requestedAt"`
}

// remoteStore is the join tables: the one the program wired, or a store over the open database.
func (s *Server) remoteStore(rs *Deps) *remote.Store {
	if rs.Remote != nil {
		return rs.Remote
	}
	return remote.Open(rs.DB)
}

// joinCommand is the line the page shows: the address a machine asks to join, reached the way the browser reaches
// this server.
func (s *Server) joinCommand(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	base := rs.JoinBase
	if base == "" {
		base = r.Host
	}
	writeJSON(w, http.StatusOK, joinCommandJSON{
		Command: remote.JoinCommand(base), CurlCommand: remote.JoinCurlCommand(base), PlainHTTP: r.TLS == nil,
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
		encoders := p.Encoders
		if encoders == nil {
			encoders = []string{}
		}
		out = append(out, joinRequestJSON{ID: p.ID, Name: p.Name, Address: p.Address, Hostname: p.Name,
			OS: p.OS, Arch: p.Arch, Version: p.Version, Encoders: encoders,
			RequestedAt: p.CreatedAt.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, out)
}

// allowJoinRequest adds the worker under its server-assigned name and answers its list row, which is
// what the page navigates to.
func (s *Server) allowJoinRequest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	reqID := r.PathValue("id")
	id, err := s.remoteStore(rs).Allow(ctx, reqID)
	if !s.pairingError(rs, w, "allow", reqID, err) {
		return
	}
	wk, err := s.workerStore(rs).Get(ctx, id)
	if err != nil {
		// The worker row was committed by Allow, so this is a read that failed after it, not a refused join.
		s.logPairingFailure(rs, "allow", reqID, err)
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
		s.logPairingFailure(rs, "allow", reqID, err)
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// denyJoinRequest says no; the other machine's poll learns it and stops.
func (s *Server) denyJoinRequest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	err := s.remoteStore(rs).Deny(r.Context(), r.PathValue("id"))
	if !s.pairingError(rs, w, "deny", r.PathValue("id"), err) {
		return
	}
	// Deny changes the pairing list alone: no worker joined (live-events-api.md v4).
	s.changed(rs, events.KindPairingChanged, r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// removedWhy is the reason a removed worker's jobs carry in their History: not a lost lease, so it is never counted as one.
const removedWhy = "its worker was removed"

// removeWorker forgets a remote worker, online or not (page 10's Remove). Its token is refused as removed from then on,
// and the jobs it was running go back to the queue in this request.
func (s *Server) removeWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	id := r.PathValue("id")
	err := s.remoteStore(rs).Remove(r.Context(), id)
	switch {
	case errors.Is(err, remote.ErrWorkerNotFound):
		writeError(w, http.StatusNotFound, "worker_not_found", "That worker doesn't exist.", "", 0)
	case errors.Is(err, remote.ErrLocalWorker):
		writeError(w, http.StatusConflict, "local_worker", "This computer can't be removed.", "", 0)
	case err != nil:
		internalError(w)
	default:
		s.releaseRemoved(r.Context(), rs, id)
		// Remove changes the workers list alone: no pairing request was answered (live-events-api.md v4).
		s.changed(rs, events.KindWorkerChanged, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

// releaseRemoved puts back the jobs a removed worker was running, as an expired lease would. If that fails, their
// leases run out and the sweep puts them back, so the error is not an answer to the caller.
func (s *Server) releaseRemoved(ctx context.Context, rs *Deps, workerID string) {
	if rs == nil || rs.Jobs == nil {
		return
	}
	released, err := rs.Jobs.ReleaseWorker(ctx, workerID, removedWhy, remote.LeaseFor)
	if err != nil {
		return
	}
	for _, e := range released {
		s.forgetProgress(e.LeaseID)
		if e.Path == "" || !remote.IsLeaseID(e.LeaseID) {
			continue
		}
		_ = os.RemoveAll(transferFolder(e.Path, e.ID, e.LeaseID))
	}
}

// pairingError writes the answer to an Allow or Deny that did not happen. It reports whether the
// caller may carry on.
func (s *Server) pairingError(rs *Deps, w http.ResponseWriter, action, requestID string, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, remote.ErrRequestAnswered):
		writeError(w, http.StatusConflict, "join_request_answered", "That request was already answered.", "", 0)
	case errors.Is(err, remote.ErrJoinExpired):
		writeError(w, http.StatusGone, "join_request_expired", "That request ran out of time. Ask to join again to send a new one.", "", 0)
	case errors.Is(err, remote.ErrLocalWorker):
		writeError(w, http.StatusConflict, "local_worker", "That name belongs to this computer. Give the other machine another name.", "", 0)
	default:
		s.logPairingFailure(rs, action, requestID, err)
		internalError(w)
	}
	return false
}

// logPairingFailure writes the cause of an Allow or Deny that failed inside the server into the event log, with the
// request id. The person is told only "Something went wrong. Try again.", so this line is the only record of why.
func (s *Server) logPairingFailure(rs *Deps, action, requestID string, err error) {
	if rs == nil || rs.Events == nil {
		return
	}
	_ = rs.Events.Emit(events.Event{
		Level: events.LevelError, Kind: events.KindError, Code: "pairing.failed", Source: "workers",
		Message: fmt.Sprintf("%s of join request %s failed: %v", action, requestID, err),
	})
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
