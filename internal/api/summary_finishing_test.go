// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// summaryFinishing reads summary.workers.finishing.
func summaryFinishing(t *testing.T, e *env, cookie *http.Cookie) int {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/summary", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Workers struct {
			Finishing int `json:"finishing"`
		} `json:"workers"`
	}
	decodeInto(t, rec, &out)
	return out.Workers.Finishing
}

// checkFinishingCountsEveryRunningJob: while pause for all is on, workers.finishing is every job still running,
// on this computer and on a paired one, and it counts down as each finishes.
func checkFinishingCountsEveryRunningJob(t *testing.T, e *env, cookie *http.Cookie) {
	ctx := context.Background()
	lib := mustAddLibraryWithWorkflow(t, e, 1, 1, t.TempDir())
	ids := mustEnqueueWaiting(t, e, lib, "a.mkv", "b.mkv")

	local, err := e.queue.Claim(ctx, "local", jobs.ClaimOptions{Order: jobs.OrderOldest})
	if err != nil || local == nil || local.ID != ids[0] {
		t.Fatalf("local claim %+v err %v, want job %d", local, err, ids[0])
	}
	remote, err := e.queue.Claim(ctx, "remote-1", jobs.ClaimOptions{Order: jobs.OrderOldest})
	if err != nil || remote == nil || remote.ID != ids[1] {
		t.Fatalf("remote claim %+v err %v, want job %d", remote, err, ids[1])
	}

	if rec := e.do(http.MethodPost, "/api/v2/workers/all/drain", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("drain: %d %s", rec.Code, rec.Body)
	}
	if got := summaryFinishing(t, e, cookie); got != 2 {
		t.Fatalf("finishing with pause for all and one local and one remote job running = %d, want 2", got)
	}

	if err := e.queue.Finish(ctx, local.ID, local.Attempt, jobs.Result{Verdict: jobs.VerdictDone, Outcome: "smaller"}); err != nil {
		t.Fatal(err)
	}
	if got := summaryFinishing(t, e, cookie); got != 1 {
		t.Fatalf("finishing after the local job finished = %d, want 1", got)
	}

	if rec := e.do(http.MethodPost, "/api/v2/workers/all/start", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("start all: %d %s", rec.Code, rec.Body)
	}
	if got := summaryFinishing(t, e, cookie); got != 0 {
		t.Fatalf("finishing when not paused for all = %d, want 0", got)
	}
}

// TestSummaryFinishingCountsRemoteJobsWithAPauser: the server runs a worker of its own and has paired ones.
func TestSummaryFinishingCountsRemoteJobsWithAPauser(t *testing.T) {
	e := newEnv(t, false)
	e.pauser = worker.New(worker.Config{WorkerID: "local", DB: e.db})
	e.ready()
	checkFinishingCountsEveryRunningJob(t, e, e.setup())
}

// TestSummaryFinishingCountsRemoteJobsWithoutAPauser: a server with only paired workers runs no worker of its own.
func TestSummaryFinishingCountsRemoteJobsWithoutAPauser(t *testing.T) {
	e := newEnv(t, true)
	checkFinishingCountsEveryRunningJob(t, e, e.setup())
}
