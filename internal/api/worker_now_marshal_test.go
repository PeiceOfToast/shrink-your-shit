// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
)

// nowRaw reads each worker row's now as the page receives it: the raw JSON, by worker name.
func nowRaw(t *testing.T, e *env, cookie *http.Cookie) map[string]string {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/workers", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("workers = %d %s", rec.Code, rec.Body)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		var name string
		if err := json.Unmarshal(r["name"], &name); err != nil {
			t.Fatal(err)
		}
		out[name] = string(r["now"])
	}
	return out
}

// A worker running nothing (idle, or offline) marshals now as an empty list, never null: the page reads the list.
// A busy worker lists its file.
func TestAnIdleOrOfflineWorkerMarshalsNowAsAnEmptyList(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	pairWorker(t, e, cookie, "Den PC") // no hello: offline, running nothing
	now := nowRaw(t, e, cookie)
	for _, name := range []string{"This computer", "Worker-001"} {
		got, ok := now[name]
		if !ok {
			t.Fatalf("no worker named %q in %v", name, now)
		}
		if got != "[]" {
			t.Errorf("%s now = %s, want [] (idle or offline, never null)", name, got)
		}
	}

	lib := addTestLibrary(t, e, "Clips")
	job, _ := enqueueJob(t, e, lib, "one.mkv")
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'running', worker_id = 'local', started_at = 1 WHERE id = ?`, job)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := nowRaw(t, e, cookie)["This computer"]; got == "[]" || got == "null" {
		t.Errorf("busy This computer now = %s, want its one file listed", got)
	}
}
