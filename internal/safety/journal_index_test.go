// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// A fresh store has the per-job index on the journal after its migrations run; the jobs list and the put-back check
// read the journal by job, and without it they scan every row.
func TestTheJournalIsIndexedByJob(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Read().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'replace_journal_job'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("replace_journal_job index count = %d; want 1", n)
	}
}
