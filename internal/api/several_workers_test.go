// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"
)

// The dashboard says "converting X of Y workers": Y is the online workers and X the workers with a job running. Two
// files on this computer read "1 of 1", not "2 of 1" (the page counts workers, not files).
func TestSummaryCountsWorkersNotJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	lib := addTestLibrary(t, e, "Clips")
	first, _ := enqueueJob(t, e, lib, "one.mkv")
	second, _ := enqueueJob(t, e, lib, "two.mkv")
	// Two files running on this computer's one worker: a claim takes one file at a time, so the rows are set directly.
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'running', worker_id = 'local', started_at = 1 WHERE id IN (?, ?)`, first, second)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	rec := e.do(http.MethodGet, "/api/v2/summary", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Converting struct {
			Running int `json:"running"`
			Workers int `json:"workers"`
		} `json:"converting"`
	}
	decodeInto(t, rec, &out)
	if out.Converting.Running != 1 {
		t.Errorf("converting.running = %d, want 1: the one worker with a job running, not the job count", out.Converting.Running)
	}
	if out.Converting.Workers != 1 {
		t.Errorf("converting.workers = %d, want 1: this computer, the one online worker", out.Converting.Workers)
	}
}

// A job's worker is the name the Workers page shows, never the raw worker id.
func TestJobRowNamesTheWorker(t *testing.T) {
	e := newEnv(t, true)
	e.srv.Jobs(e.queue, e.catalog, e.flows, e.bus, nil)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	claimed(t, claimAs(t, e, a.Token))

	rec := e.do(http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d", jobID), "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Worker string `json:"worker"`
	}
	decodeInto(t, rec, &out)
	if out.Worker != "Worker-001" {
		t.Errorf("job worker = %q, want the worker's server name Worker-001", out.Worker)
	}
}
