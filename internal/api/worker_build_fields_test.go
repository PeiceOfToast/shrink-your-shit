// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// buildFieldsJSON is what a worker row says about the build it runs (field-test findings 3 and 7): the build its hello
// reported, this server's build, whether they differ, and when the server last heard from it.
type buildFieldsJSON struct {
	ID            string  `json:"id"`
	Version       *string `json:"version"`
	ServerVersion string  `json:"serverVersion"`
	OlderBuild    bool    `json:"olderBuild"`
	LastSeen      *string `json:"lastSeen"`
}

// A paired worker's row names the build its hello reported and flags it when that differs from this server's build; a
// worker that never said hello names none. This computer is the server's own build and is live now.
func TestWorkerRowsSayWhichBuildTheyRun(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	old := pairWorker(t, e, cookie, "Den PC")
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + old.Token, "X-SYP-Worker": "rebuild-de03840; api=1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	quiet := pairWorker(t, e, cookie, "Quiet PC")

	var list []buildFieldsJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	byID := map[string]buildFieldsJSON{}
	for _, row := range list {
		byID[row.ID] = row
	}

	den, ok := byID[old.WorkerID]
	if !ok {
		t.Fatalf("list = %+v; want the paired worker %s", list, old.WorkerID)
	}
	if den.Version == nil || *den.Version != "rebuild-de03840" || den.ServerVersion != "test-version" || !den.OlderBuild || den.LastSeen == nil {
		t.Errorf("paired worker's row = %+v; want its reported build, the server's build, older true, last seen set", den)
	}

	var detail buildFieldsJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/"+old.WorkerID, &detail)
	if detail.Version == nil || *detail.Version != "rebuild-de03840" || !detail.OlderBuild || detail.LastSeen == nil {
		t.Errorf("paired worker's detail = %+v; want the same build fields as the list", detail)
	}

	// Joining sends the build too, so a worker that joined and never said hello reports its join build, not none.
	q, ok := byID[quiet.WorkerID]
	if !ok {
		t.Fatalf("list = %+v; want the quiet worker %s", list, quiet.WorkerID)
	}
	if q.Version == nil || *q.Version != "test" || !q.OlderBuild || q.LastSeen != nil {
		t.Errorf("joined, never-hello worker = %+v; want its join build, older, never seen", q)
	}

	// A row with no build at all (no join line) names none and is not flagged.
	e.exec(t, `INSERT INTO workers(id, name, address, local, slots, gpu_slots)
		VALUES('bare', 'Bare', '10.0.0.9', 0, 1, 0)`)
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	for _, row := range list {
		if row.ID == "bare" && (row.Version != nil || row.OlderBuild || row.LastSeen != nil) {
			t.Errorf("worker with no build = %+v; want no version, not older, never seen", row)
		}
	}

	local := byID["local"]
	if local.Version == nil || *local.Version != "test-version" || local.OlderBuild || local.LastSeen == nil {
		t.Errorf("this computer = %+v; want the server's build, not older, live now", local)
	}
}

// A worker the page has read and another request forgot in between must not fail the page: its row loses the build
// fields and the rest of the list stands.
func TestAWorkerRemovedAfterTheRowReadDoesNotFailThePage(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	gone := pairWorker(t, e, cookie, "Forgotten PC")
	ctx := context.Background()

	// The page has read the worker; another tab forgets it before its build is filled in.
	wk, err := e.workers.Get(ctx, gone.WorkerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.remoteStore.Remove(ctx, gone.WorkerID); err != nil {
		t.Fatal(err)
	}
	deps := e.deps()
	row, err := e.srv.workerRowWithLibraries(ctx, &deps, wk, nil)
	if err != nil {
		t.Fatalf("list row for a worker removed after the read = %v; want a row with no build fields", err)
	}
	if row.Version != nil || row.OlderBuild || row.LastSeen != nil {
		t.Errorf("list row = %+v; want no version, not older, never seen", row)
	}

	// The detail route reads the same row after the same read, so it must tolerate the removal too.
	d, err := e.srv.workerDetail(ctx, &deps, wk)
	if err != nil {
		t.Fatalf("detail for a worker removed after the read = %v; want a row with no build fields", err)
	}
	if d.Version != nil || d.OlderBuild || d.LastSeen != nil {
		t.Errorf("detail = %+v; want no version, not older, never seen", d)
	}
}

// A worker running the server's own build is not flagged: older means "not this build", and equal is equal.
func TestAWorkerOnTheServersOwnBuildIsNotFlagged(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	same := pairWorker(t, e, cookie, "Same Build PC")
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + same.Token, "X-SYP-Worker": "test-version; api=1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}

	var list []buildFieldsJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	for _, row := range list {
		if row.ID == same.WorkerID {
			if row.Version == nil || *row.Version != "test-version" || row.OlderBuild {
				t.Errorf("same-build worker = %+v; want version test-version and not flagged", row)
			}
			return
		}
	}
	t.Fatalf("list = %+v; want the paired worker %s", list, same.WorkerID)
}

// lastSeen is when the hello arrived, not when the page was read: time moving on since must not change it.
func TestAWorkersLastSeenIsItsHelloTime(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	w := pairWorker(t, e, cookie, "Seen PC")
	e.clock.Advance(5 * time.Minute)
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + w.Token, "X-SYP-Worker": "test; api=1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	e.clock.Advance(time.Hour) // a page that read the clock instead would say 05:05, not 04:05.

	var list []buildFieldsJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	for _, row := range list {
		if row.ID == w.WorkerID {
			if row.LastSeen == nil || *row.LastSeen != "2026-11-27T04:05:00Z" {
				t.Errorf("lastSeen = %v; want the hello's own time 2026-11-27T04:05:00Z", row.LastSeen)
			}
			return
		}
	}
	t.Fatalf("list = %+v; want the paired worker %s", list, w.WorkerID)
}
