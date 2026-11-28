// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// TestSummaryPausedIsTheAllWorkersPauseOnly: summary.workers.paused is the pause for all workers. A worker's own pause
// shows on its own row, not here, and pause for all shows here.
func TestSummaryPausedIsTheAllWorkersPauseOnly(t *testing.T) {
	e := newEnv(t, false)
	e.pauser = worker.New(worker.Config{WorkerID: "local", DB: e.db})
	e.ready()
	cookie := e.setup()

	summaryPaused := func() bool {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v2/summary", "", withSession(cookie), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("summary: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			Workers struct {
				Paused bool `json:"paused"`
			} `json:"workers"`
		}
		decodeInto(t, rec, &out)
		return out.Workers.Paused
	}

	if rec := e.do(http.MethodPost, "/api/v2/workers/local/pause", `{"finish":true}`, write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", rec.Code, rec.Body)
	}
	if summaryPaused() {
		t.Errorf("summary.workers.paused = true after the worker's own pause; it must be the all-workers pause only")
	}
	if rec := e.do(http.MethodPost, "/api/v2/workers/all/start", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("start all: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodPost, "/api/v2/workers/all/drain", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("drain: %d %s", rec.Code, rec.Body)
	}
	if !summaryPaused() {
		t.Errorf("summary.workers.paused = false after pause for all; it must be true")
	}
}
