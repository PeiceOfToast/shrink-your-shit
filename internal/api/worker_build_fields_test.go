// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"testing"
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
