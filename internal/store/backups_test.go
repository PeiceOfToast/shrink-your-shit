// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openBackupStore(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	return db
}

// A backup is a copy of the database with its reason, app version and schema version, and it lists newest first.
func TestMakeBackupKeepsTheCopyAndItsDetails(t *testing.T) {
	db := openBackupStore(t)
	at := time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC)
	b, err := db.MakeBackup("manual", "1.2.3", at)
	if err != nil {
		t.Fatal(err)
	}
	if b.Reason != "manual" || b.AppVersion != "1.2.3" || b.SchemaVersion == 0 || b.SizeBytes == 0 || !b.CreatedAt.Equal(at) {
		t.Errorf("details = %+v", b)
	}
	raw, err := os.ReadFile(db.BackupFolder() + "/" + b.ID + ".db")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "SQLite format 3\x00") {
		t.Error("the copy is not a SQLite database")
	}
	list, err := db.ListBackups()
	if err != nil || len(list) != 1 || list[0].ID != b.ID {
		t.Errorf("list = %+v, %v", list, err)
	}
}

// Prune keeps the newest keep backups, and never removes the one it is told to protect, even past the count.
func TestPruneKeepsNewestAndProtected(t *testing.T) {
	db := openBackupStore(t)
	base := time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC)
	var ids []string
	for i := 0; i < 4; i++ {
		// The keep count applies to app-made copies, so these are made by the app, not by hand.
		b, err := db.MakeBackup("before_update", "1", base.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
	}
	oldest := ids[0]
	if err := db.PruneBackups(2, oldest); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListBackups()
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, b := range list {
		kept[b.ID] = true
	}
	if len(list) != 3 || !kept[ids[3]] || !kept[ids[2]] || !kept[oldest] || kept[ids[1]] {
		t.Errorf("after prune keep 2 (protecting the oldest) = %v, want the two newest and the protected one", kept)
	}
}

// Ids are numbers the store made. Anything else cannot name a path outside the backups folder, and the files it would
// name are really there, so a refusal is the validator's doing and not a missing file: a non-canonical spelling of a
// present backup ("01") and a file just outside the folder ("../outside") both stay untouched.
func TestBackupIDsCannotNameAPath(t *testing.T) {
	db := openBackupStore(t)
	folder := db.BackupFolder()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	present := folder + "/01.db"
	outside := folder + "/../outside.db"
	for _, p := range []string{present, outside} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"", "0", "-1", "../outside", "1/../2", "01", "1.db", "abc"} {
		if _, err := db.BackupPath(id); !errors.Is(err, ErrBackupNotFound) {
			t.Errorf("BackupPath(%q) = %v, want not found", id, err)
		}
		if err := db.DeleteBackup(id); !errors.Is(err, ErrBackupNotFound) {
			t.Errorf("DeleteBackup(%q) = %v, want not found", id, err)
		}
	}
	for _, p := range []string{present, outside} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed by a refused id: %v", p, err)
		}
	}
}

// Delete removes both files, and a second delete finds nothing.
func TestDeleteBackupRemovesBothFiles(t *testing.T) {
	db := openBackupStore(t)
	b, err := db.MakeBackup("manual", "1", time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteBackup(b.ID); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".db", ".json"} {
		if _, err := os.Stat(db.BackupFolder() + "/" + b.ID + ext); !os.IsNotExist(err) {
			t.Errorf("%s still exists after delete: %v", ext, err)
		}
	}
	if err := db.DeleteBackup(b.ID); !errors.Is(err, ErrBackupNotFound) {
		t.Errorf("second delete = %v, want not found", err)
	}
}

// The keep count applies to the copies the app makes. A backup the person made by hand is never pruned, however old.
func TestPruneNeverRemovesAManualBackup(t *testing.T) {
	db := openBackupStore(t)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 7, 0, 0, 0, time.UTC) }
	manual := []string{}
	for _, d := range []int{1, 2} {
		b, err := db.MakeBackup("manual", "1", day(d))
		if err != nil {
			t.Fatal(err)
		}
		manual = append(manual, b.ID)
	}
	var auto []string
	for _, d := range []int{3, 4, 5} {
		b, err := db.MakeBackup("before_update", "1", day(d))
		if err != nil {
			t.Fatal(err)
		}
		auto = append(auto, b.ID)
	}
	if err := db.PruneBackups(1, ""); err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	list, err := db.ListBackups()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range list {
		kept[b.ID] = true
	}
	for _, id := range manual {
		if !kept[id] {
			t.Errorf("manual backup %s was pruned; the keep count must not touch the person's backups", id)
		}
	}
	if !kept[auto[2]] || kept[auto[0]] || kept[auto[1]] {
		t.Errorf("app-made backups after keep 1 = %v; want only the newest, %s", kept, auto[2])
	}
}

// A backup that cannot fit on its disk is refused before anything is copied: nothing is written, and the refusal says
// how much was free and how much it needed.
func TestBackupRefusedWhenTheDiskCannotHoldIt(t *testing.T) {
	db := openBackupStore(t)
	db.freeBytes = func(string) (uint64, error) { return 1, nil }
	_, err := db.MakeBackup("manual", "1", time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrNotEnoughSpace) {
		t.Fatalf("make on a full disk = %v, want not enough space", err)
	}
	list, lerr := db.ListBackups()
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(list) != 0 {
		t.Errorf("a refused backup left %d files behind; want none", len(list))
	}
}

// A start-up sweep removes the upload and download copies a stopped process left, by the app's own names, and nothing
// else in the backups folder.
func TestSweepBackupTempsRemovesOnlyOurOwnCopies(t *testing.T) {
	db := openBackupStore(t)
	dir := db.BackupFolder()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := []string{"upload-1795899379135276009.db", "download-1795899379135276010.db"}
	kept := []string{"1795899379135276011.db", "upload-abc.db", "download-12x.db", "notes.txt", "upload-1.json"}
	for _, n := range append(append([]string{}, gone...), kept...) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SweepBackupTemps(); err != nil {
		t.Fatal(err)
	}
	for _, n := range gone {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("%s was not removed at start-up", n)
		}
	}
	for _, n := range kept {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s was removed; only the app's own copies are swept: %v", n, err)
		}
	}
}
