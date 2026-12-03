// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
)

// A worker running two files lists both in the order they began, so the page shows every file, not the last one.
func TestWorkerNowListsEveryRunningFileInStartOrder(t *testing.T) {
	f := newJobsFixture(t)
	first := f.waiting
	lib := addTestLibrary(t, f.e, "Clips two")
	second, _ := enqueueJob(t, f.e, lib, "two.mkv")
	// Both start on this computer: the earlier start is "two.mkv", so it lists first.
	if err := f.e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE jobs SET state = 'running', worker_id = 'local', started_at = 2000 WHERE id = ?`, first); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE jobs SET state = 'running', worker_id = 'local', started_at = 1000 WHERE id = ?`, second)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	var d workerDetailJSON
	f.e.getWorkerJSON(t, f.cookie, "/api/v2/workers/local", &d)
	if d.State != "converting" || len(d.Now) != 2 {
		t.Fatalf("state = %q now = %+v; want converting with both files", d.State, d.Now)
	}
	if d.Now[0].JobID != fmt.Sprint(second) || d.Now[0].File != "two.mkv" ||
		d.Now[1].JobID != fmt.Sprint(first) || d.Now[1].File != "one.mkv" {
		t.Errorf("now = %+v; want two.mkv (started first) then one.mkv", d.Now)
	}
}
