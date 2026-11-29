// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// The job half of a paired machine: a lease taken back mid-run stops the run, reports nothing, and removes the
// staging it made. The file is another worker's now, so nothing of this one may survive it (L-REM-3).

// TestLeaseGoneStopsTheRunAndLeavesNoStaging: the renew answers 409, so the client cancels the run's context, waits
// for it to stop, removes the staged folder, and never calls finish.
func TestLeaseGoneStopsTheRunAndLeavesNoStaging(t *testing.T) {
	var renews, finishes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/worker/v2/renew":
			renews.Add(1)
			w.WriteHeader(http.StatusConflict)
		case "/api/worker/v2/finish":
			finishes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	folder := t.TempDir()
	stagedPath := filepath.Join(folder, "out.mkv")
	c := &Client{Address: srv.URL, RenewEvery: 5 * time.Millisecond}
	c.token = "test-token" // Run would have set this at Allow; the job calls carry it
	ran := make(chan error, 1)
	c.Runner = func(ctx context.Context, _ ClaimedJob, _ func(Event)) Result {
		if err := os.WriteFile(stagedPath, []byte("staged"), 0o600); err != nil {
			ran <- err
			return Result{}
		}
		<-ctx.Done()
		ran <- ctx.Err()
		return Result{Verdict: "done", Outcome: "smaller", Staged: &StagedRun{Folder: folder, Path: stagedPath}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.runOne(ctx, ClaimedJob{ID: "42", Attempt: 1, LeaseID: "lease-1"})

	if err := <-ran; err == nil {
		t.Error("the run was not cancelled when its job went back to the queue")
	}
	if renews.Load() == 0 {
		t.Fatal("no renew was sent, so the lease was never asked about")
	}
	if n := finishes.Load(); n != 0 {
		t.Errorf("%d finish calls; a job whose lease was taken back reports nothing", n)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the staged folder is still there after the lease went")
	}
}
