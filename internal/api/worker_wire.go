// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The worker wire (/api/worker/v2/*): what the other machine itself calls. It has its own tokens,
// checked here and nowhere else, and one transport rule — plain HTTP only from this network. It
// never sees the browser's session or the access token, and the browser's token never works here.

type joinBodyJSON struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type joinWireJSON struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	ExpiresAt string `json:"expiresAt"`
}

type joinStateWireJSON struct {
	State    string `json:"state"`
	WorkerID string `json:"workerId,omitempty"`
	Name     string `json:"name,omitempty"`
	Token    string `json:"token,omitempty"`
	API      int    `json:"api,omitempty"`
}

type helloWireJSON struct {
	WorkerID            string `json:"workerId"`
	Name                string `json:"name"`
	HeartbeatSeconds    int    `json:"heartbeatSeconds"`
	OfflineAfterSeconds int    `json:"offlineAfterSeconds"`
}

// workerJoin is POST /api/worker/v2/join: the code and this machine's name. A wrong code answers
// after 500 ms with the same sentence an expired one gets; too many from one address are refused.
func (s *Server) workerJoin(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	var in joinBodyJSON
	if !decode(w, r, &in) {
		return
	}
	j, err := s.remoteStore(rs).Join(r.Context(), in.Code, in.Name, remoteHost(r), workerProtocol(r))
	switch {
	case errors.Is(err, remote.ErrBadCode):
		writeError(w, http.StatusForbidden, "join_refused", "That code isn't right, or it has expired.", "", 0)
	case errors.Is(err, remote.ErrTooManyTries):
		writeError(w, http.StatusTooManyRequests, "too_many_tries",
			"Too many wrong codes from this machine. Wait a while, then try again.", "",
			int(remote.PairingFailWindow.Seconds()))
	case errors.Is(err, remote.ErrTooManyWaiting):
		writeError(w, http.StatusServiceUnavailable, "too_many_join_requests",
			"Too many machines are waiting to join. Answer one, then try again.", "", 0)
	case errors.Is(err, remote.ErrBadName):
		writeError(w, http.StatusBadRequest, "invalid_request",
			"Enter a name for this computer, up to 64 characters.", "name", 0)
	case err != nil:
		internalError(w)
	default:
		writeJSON(w, http.StatusOK, joinWireJSON{
			ID: j.ID, Secret: j.Secret, ExpiresAt: j.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
}

// workerJoinState is the joining machine's poll: pending, allowed with its token, or a refusal. An
// unknown request and a wrong secret answer the same, so neither says which requests exist.
func (s *Server) workerJoinState(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	answer, err := s.remoteStore(rs).Poll(r.Context(), r.PathValue("id"), r.Header.Get("X-SYP-Join"))
	switch {
	case errors.Is(err, remote.ErrJoinNotFound):
		writeError(w, http.StatusNotFound, "join_not_found", "This join request isn't here any more.", "", 0)
	case errors.Is(err, remote.ErrJoinExpired):
		writeError(w, http.StatusGone, "join_expired", "This join request ran out of time. Make a new code.", "", 0)
	case errors.Is(err, remote.ErrJoinDenied):
		writeError(w, http.StatusForbidden, "join_denied", "This computer was not allowed to join.", "", 0)
	case err != nil:
		internalError(w)
	default:
		writeJSON(w, http.StatusOK, joinStateWireJSON{
			State: answer.State, WorkerID: answer.WorkerID, Name: answer.Name,
			Token: answer.Token, API: remote.Protocol,
		})
	}
}

// workerHello is the heartbeat: the token names the worker, and the time and protocol are kept.
func (s *Server) workerHello(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	wk, err := s.remoteStore(rs).Hello(r.Context(), token, workerProtocol(r))
	if errors.Is(err, remote.ErrBadToken) {
		writeWorkerToken(w)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, helloWireJSON{
		WorkerID: wk.ID, Name: wk.Name,
		HeartbeatSeconds:    int(remote.HeartbeatEvery.Seconds()),
		OfflineAfterSeconds: int(remote.OfflineAfter.Seconds()),
	})
}

// writeWorkerToken is the one sentence a removed worker's token gets: pair it again.
func writeWorkerToken(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "worker_token",
		"This worker was removed, or its token is no longer valid. Pair it again.", "", 0)
}

// workerTransport refuses plain HTTP from outside this network, and plain HTTP through a proxy. A
// forwarding header means the client this server sees is the proxy: from anywhere in the world a
// same-host proxy makes every client look like loopback, so the real client is unknown. A worker
// never needs one: the pairing command carries this machine's own LAN address. TLS may come from
// anywhere: it is a proxy's termination, not this server's listener (L-REM-2, backend-plan §8).
func workerTransport(w http.ResponseWriter, r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !forwarded(r) && remote.InLAN(remoteHost(r)) {
		return true
	}
	writeError(w, http.StatusForbidden, "https_required",
		"This computer only takes workers from its own network over plain HTTP. Use an HTTPS address from anywhere else.", "", 0)
	return false
}

// forwarded says the request came through a proxy, which every proxy names one way or another.
func forwarded(r *http.Request) bool {
	for _, name := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Forwarded-Proto"} {
		if len(r.Header.Values(name)) != 0 {
			return true
		}
	}
	return false
}

// workerProtocol is the worker's X-SYP-Worker line, kept with the worker: "<version>; api=<n>", with
// control characters dropped and capped.
func workerProtocol(r *http.Request) string {
	v := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, r.Header.Get("X-SYP-Worker"))
	v = strings.TrimSpace(v)
	if len(v) > 64 {
		v = v[:64]
	}
	return v
}
