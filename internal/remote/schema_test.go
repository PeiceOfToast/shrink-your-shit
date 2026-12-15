// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"database/sql"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// pairedSchema22 is a database at schema 22 with paired workers from before migrations 23 and 24:
// Worker-002 and Worker-007 (names the counter must step past), "Den PC" (a hostname name), and each
// with a token and a library. It is made the way cmd/syp's upgrade tests make old installs: migrate
// to the newest schema, then take migrations 23, 24 and 25 back out and pin the version at 22.
func pairedSchema22(t *testing.T) (string, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		for _, s := range []string{
			`DROP TABLE removed_worker_tokens`,
			`DROP TABLE worker_name_counter`,
			`ALTER TABLE workers DROP COLUMN hostname`,
			`DROP INDEX worker_join_requests_machine`,
			`DROP INDEX worker_join_requests_address`,
			`ALTER TABLE worker_join_requests DROP COLUMN machine_id`,
			`ALTER TABLE worker_join_requests DROP COLUMN os`,
			`ALTER TABLE worker_join_requests DROP COLUMN arch`,
			`ALTER TABLE worker_join_requests DROP COLUMN version`,
			`ALTER TABLE worker_join_requests DROP COLUMN encoders`,
			`PRAGMA user_version = 22`,
		} {
			if _, err := tx.Exec(s); err != nil {
				return err
			}
		}
		// The paired workers as schema 22 stored them: the name was the joining machine's hostname or
		// the server's old choice, and there was no hostname column.
		for _, w := range []struct{ id, name, token string }{
			{"w-two", "Worker-002", "token-two"},
			{"w-seven", "Worker-007", "token-seven"},
			{"w-den", "Den PC", "token-den"},
		} {
			if _, err := tx.Exec(`INSERT INTO workers(id, name, address, local, slots, gpu_slots, last_seen, protocol)
				VALUES (?, ?, '10.0.0.5', 0, 1, 0, NULL, 'test; api=1')`, w.id, w.name); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO worker_tokens(token_hash, worker_id, created_at) VALUES (?, ?, 1)`,
				hashSecret(w.token), w.id); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO worker_libraries(worker_id, library_id, worker_path, mode)
				VALUES (?, 7, '/mnt/movies', 'read')`, w.id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return dir, db
}

// The counter seeds above the highest existing Worker-NNN, so the next join after a schema 22
// upgrade with Worker-002 and Worker-007 paired is Worker-008.
func TestCounterSeedsAboveExistingWorkerNames(t *testing.T) {
	_, db := pairedSchema22(t)
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate to 24: %v", err)
	}
	s := Open(db)
	_, name, _ := allowNew(t, s, "Shed", "10.0.0.8")
	if name != "Worker-008" {
		t.Fatalf("the next join after Worker-002 and Worker-007 is %q, want Worker-008", name)
	}
}

// Migrating a schema 22 install keeps paired workers as they were: names, tokens and libraries stay,
// each remote worker's hostname is the name it had, and this computer's hostname is empty.
func TestUpgradeWithPairedWorkersKeepsThemAndTheirHostnames(t *testing.T) {
	_, db := pairedSchema22(t)
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate to 24: %v", err)
	}
	want := map[string]string{"w-two": "Worker-002", "w-seven": "Worker-007", "w-den": "Den PC"}
	for id, name := range want {
		var got, host string
		if err := db.Read().QueryRow(`SELECT name, hostname FROM workers WHERE id = ?`, id).Scan(&got, &host); err != nil {
			t.Fatal(err)
		}
		if got != name {
			t.Errorf("worker %s name = %q, want %q kept", id, got, name)
		}
		if host != name {
			t.Errorf("worker %s hostname = %q, want the old name %q", id, host, name)
		}
	}
	var localHost string
	if err := db.Read().QueryRow(`SELECT hostname FROM workers WHERE id = 'local'`).Scan(&localHost); err != nil {
		t.Fatal(err)
	}
	if localHost != "" {
		t.Errorf("local worker hostname = %q, want empty", localHost)
	}
	for id, token := range map[string]string{"w-two": "token-two", "w-seven": "token-seven", "w-den": "token-den"} {
		var owner string
		if err := db.Read().QueryRow(`SELECT worker_id FROM worker_tokens WHERE token_hash = ?`, hashSecret(token)).Scan(&owner); err != nil {
			t.Fatalf("token for %s: %v", id, err)
		}
		if owner != id {
			t.Errorf("token for %s belongs to %s", id, owner)
		}
	}
	var libs int
	var path string
	if err := db.Read().QueryRow(`SELECT count(*), max(worker_path) FROM worker_libraries WHERE library_id = 7`).Scan(&libs, &path); err != nil {
		t.Fatal(err)
	}
	if libs != 3 || path != "/mnt/movies" {
		t.Errorf("worker libraries after upgrade = %d rows at %q, want 3 at /mnt/movies", libs, path)
	}
}
