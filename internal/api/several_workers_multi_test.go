// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// summaryConverting reads the dashboard's converting card.
func summaryConverting(t *testing.T, e *env, cookie *http.Cookie) (running, workers int) {
	t.Helper()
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
	return out.Converting.Running, out.Converting.Workers
}

// An idle paired worker that is online counts as a worker, and a busy local worker counts as running: one of two
// workers is converting, so the card reads "1 of 2".
func TestSummaryCountsAnIdlePairedWorkerAndTheBusyLocalOne(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	lib := addTestLibrary(t, e, "Clips")
	job, _ := enqueueJob(t, e, lib, "one.mkv")
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'running', worker_id = 'local', started_at = 1 WHERE id = ?`, job)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	running, workers := summaryConverting(t, e, cookie)
	if running != 1 || workers != 2 {
		t.Errorf("converting = %d of %d; want 1 of 2 (the busy local worker, and the online idle Den PC)", running, workers)
	}
}

// A paired worker that has gone offline is in neither count, even with a job still leased to it.
func TestSummaryLeavesAnOfflineWorkerOut(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	claimed(t, claimAs(t, e, a.Token))

	// Still leased (the lease runs a minute) but no hello for longer than the offline window.
	e.clock.Advance(remote.LeaseFor + time.Second)
	running, workers := summaryConverting(t, e, cookie)
	if workers != 1 || running != 0 {
		t.Errorf("converting = %d of %d with the paired worker offline; want 0 of 1 (this computer only)", running, workers)
	}
}

// Two workers' lapsed leases get one warn line each, named as the Workers page names them.
func TestLeaseSweepNamesEachWorkerInItsOwnLine(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	den := pairWorker(t, e, cookie, "Den PC")
	shed := pairWorker(t, e, cookie, "Shed PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, den, lib)
	mapForClaim(t, e, cookie, shed, lib)
	enqueueJob(t, e, lib, "one.mkv")
	enqueueJob(t, e, lib, "two.mkv")
	claimed(t, claimAs(t, e, den.Token))
	claimed(t, claimAs(t, e, shed.Token))
	warnings, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWarning, Source: "workers"})
	defer stop()

	e.clock.Advance(remote.LeaseFor + time.Second)
	if rec := workerRead(e, cookie); rec.Code != http.StatusOK {
		t.Fatalf("workers = %d %s", rec.Code, rec.Body)
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		got[nextLeaseEvent(t, warnings, events.KindWarning).Message] = true
	}
	for _, want := range []string{
		"Worker-001: 1 file went back to the queue: its worker stopped answering.",
		"Worker-002: 1 file went back to the queue: its worker stopped answering.",
	} {
		if !got[want] {
			t.Errorf("no line %q; got %v", want, got)
		}
	}
}
