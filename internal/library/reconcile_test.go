// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/PeiceOfToast/shrink-your-shit/internal/jobs" // registers the jobs table these rows go in
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// queuedRow stores a file the way a scan that queued it would, and answers the file's row id.
func queuedRow(t *testing.T, c *Catalog, lib Library, rel string) int64 {
	t.Helper()
	id, err := c.SaveFile(context.Background(), File{
		LibraryID: lib.ID, RelPath: rel, Size: 10, MTime: testNow(), FileID: "1:42",
	}, Queued, "", nil)
	if err != nil {
		t.Fatalf("save %s: %v", rel, err)
	}
	return id
}

// jobRow stores a job for the file that ended the way the test says. An empty state inserts nothing.
func jobRow(t *testing.T, db *store.DB, fileID int64, state, skipReason string) {
	t.Helper()
	if state == "" {
		return
	}
	var reason any
	if skipReason != "" {
		reason = skipReason
	}
	err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(
			`INSERT INTO jobs(file_id, library_id, path, state, queued_at, skip_reason) VALUES(?, 1, 'clip.mp4', ?, 0, ?)`,
			fileID, state, reason)
		return err
	})
	if err != nil {
		t.Fatalf("add the %s job: %v", state, err)
	}
}

// newReconcileTest is one library with room for the rows a test stores.
func newReconcileTest(t *testing.T) (*Catalog, *store.DB, Library) {
	t.Helper()
	c, db := newTestCatalog(t)
	lib, err := c.AddLibrary(context.Background(), NewLibrary{Path: newFolder(t)})
	if err != nil {
		t.Fatalf("add the library: %v", err)
	}
	return c, db, lib
}

// rowOf answers one file's row.
func rowOf(t *testing.T, c *Catalog, lib Library, rel string) File {
	t.Helper()
	files, err := c.Files(context.Background(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.RelPath == rel {
			return f
		}
	}
	t.Fatalf("no row for %s; rows: %+v", rel, files)
	return File{}
}

// TestReconcileMarksAFileItsJobSkippedAsChanged: the row a job leaves behind when it skips a file
// it says was replaced. The row is still queued and no job holds it, so nothing would ever look at
// it again: it is marked for the next scan, which settles, probes and queues it.
func TestReconcileMarksAFileItsJobSkippedAsChanged(t *testing.T) {
	c, db, lib := newReconcileTest(t)
	fileID := queuedRow(t, c, lib, "clip.mp4")
	jobRow(t, db, fileID, "done", "")
	jobRow(t, db, fileID, "skipped", "file.changed")

	n, err := c.ReconcileQueued(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n != 1 {
		t.Errorf("reconciled %d rows, want the one stranded row", n)
	}
	if f := rowOf(t, c, lib, "clip.mp4"); f.State != StillChanging {
		t.Errorf("row = %+v, want still_changing so the next scan looks at the file again", f)
	}
}

// TestReconcileLeavesEveryOtherFileAlone: a file a job is waiting for, or whose latest job ended
// any other way, has not lost the job that holds it. Marking those would probe and queue them again
// after every start, which is a retry loop for a file that keeps failing.
func TestReconcileLeavesEveryOtherFileAlone(t *testing.T) {
	cases := []struct {
		name  string
		state State // the row's state; the zero value is queued
		jobs  func(t *testing.T, db *store.DB, fileID int64)
	}{
		{"a job is waiting", "", func(t *testing.T, db *store.DB, id int64) {
			jobRow(t, db, id, "waiting", "")
		}},
		{"its latest job was done", "", func(t *testing.T, db *store.DB, id int64) {
			jobRow(t, db, id, "skipped", "file.changed")
			jobRow(t, db, id, "done", "")
		}},
		{"its latest job skipped for another reason", "", func(t *testing.T, db *store.DB, id int64) {
			jobRow(t, db, id, "skipped", "flow.nothing")
		}},
		{"its latest job failed", "", func(t *testing.T, db *store.DB, id int64) {
			jobRow(t, db, id, "failed", "")
		}},
		{"its row was settled by a later scan", Skipped, func(t *testing.T, db *store.DB, id int64) {
			jobRow(t, db, id, "skipped", "file.changed")
		}},
		{"it has no job", "", func(t *testing.T, _ *store.DB, _ int64) {}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			catalog, db, lib := newReconcileTest(t)
			fileID := queuedRow(t, catalog, lib, "clip.mp4")
			if c.state != "" {
				if _, err := catalog.SaveFile(context.Background(), File{
					LibraryID: lib.ID, RelPath: "clip.mp4", Size: 10, MTime: testNow(), FileID: "1:42",
				}, c.state, "", nil); err != nil {
					t.Fatalf("settle the row: %v", err)
				}
			}
			c.jobs(t, db, fileID)

			n, err := catalog.ReconcileQueued(context.Background())
			if err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			if n != 0 {
				t.Errorf("reconciled %d rows, want none", n)
			}
			want := c.state
			if want == "" {
				want = Queued
			}
			if f := rowOf(t, catalog, lib, "clip.mp4"); f.State != want {
				t.Errorf("row = %+v, want it left %s", f, want)
			}
		})
	}
}
