// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package share

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// TestShippedMigration16HasTheSharePauseColumns: migration 16 shipped (rebuild 588cdb0b) with the two library
// columns a share pause uses. It must stay byte-for-byte as shipped, and no later migration may add them again:
// the store keeps one schema number, so a database at 16 would run that migration and fail on a duplicate column.
func TestShippedMigration16HasTheSharePauseColumns(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"share_paused", "share_down_at"} {
		var n int
		if err := db.Read().QueryRow(`SELECT COUNT(*) FROM pragma_table_info('libraries') WHERE name = ?`, col).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("libraries.%s present %d times after migrating, want once", col, n)
		}
	}
	// Migrating again (a restart) must not fail.
	if err := db.Migrate(); err != nil {
		t.Errorf("a second Migrate failed: %v", err)
	}
}
