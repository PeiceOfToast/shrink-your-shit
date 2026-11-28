// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package share

import (
	"context"
	"database/sql"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// TestUpgradeFrom16AddsTheSharePauseColumns: migration 16 ships without the two share-pause columns, so a database
// that has already run 16 gains them from 17. The store skips a version it has applied, so a column added inside 16
// would never reach that database; this is the upgrade that has to work before the share screens open (S3-7 slice 5).
func TestUpgradeFrom16AddsTheSharePauseColumns(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO libraries (name, path) VALUES ('Films', '/var/lib/syp/shares/1')`)
		return err
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}

	// What a build that shipped migration 16 leaves: its tables, no share-pause columns, the database at 16.
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		for _, s := range []string{
			`ALTER TABLE libraries DROP COLUMN share_paused`,
			`ALTER TABLE libraries DROP COLUMN share_down_at`,
			`PRAGMA user_version = 16`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		db.Close()
		t.Fatalf("make the database a schema 16 install: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatalf("upgrade the schema 16 install: %v", err)
	}

	var version, columns int
	if err := db.Read().QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 17 {
		t.Errorf("schema version after the upgrade = %d, want 17", version)
	}
	if err := db.Read().QueryRow(`SELECT count(*) FROM pragma_table_info('libraries')
		WHERE name IN ('share_paused', 'share_down_at')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 2 {
		t.Fatalf("share-pause columns after the upgrade = %d, want both", columns)
	}
	// The library that was there before the upgrade reads the columns with their defaults.
	var paused int
	var at sql.NullInt64
	if err := db.Read().QueryRow(`SELECT share_paused, share_down_at FROM libraries WHERE name = 'Films'`).
		Scan(&paused, &at); err != nil {
		t.Fatal(err)
	}
	if paused != 0 || at.Valid {
		t.Errorf("the library before the upgrade = paused %d, down at %v; want 0 and NULL", paused, at)
	}
}
