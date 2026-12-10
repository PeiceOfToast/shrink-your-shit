// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Migration 19 is pairing a second machine (page 10's Add worker): the codes a pairing starts with,
// the requests the other machine makes, the tokens it is given, and the failures an address makes.
// A worker also learns when it was last heard from and which protocol it speaks (L-REM-1).
//
// 18 is the Connections store in the unmerged PR #986; this one takes the next number after it. If
// #986 lands first the versions are contiguous; if this lands first, 18 is filled by that PR.
func init() {
	store.Register(store.Migration{Version: 19, Name: "worker-pairing", Up: createPairing})
	store.Register(store.Migration{Version: 20, Name: "worker-libraries", Up: createWorkerLibraries})
	store.Register(store.Migration{Version: 24, Name: "worker-names", Up: createWorkerNames})
	store.Register(store.Migration{Version: 25, Name: "worker-join-machine", Up: createJoinMachine})
	store.Register(store.Migration{Version: 26, Name: "worker-removed-tokens", Up: createRemovedTokens})
}

// createJoinMachine is migration 25: a join asks with no code, so a request carries the machine it came from (a
// random id the machine keeps), what it runs on, and the encoder families it has. The pairing columns stay and are
// no longer written; a request never depends on a pairing row.
func createJoinMachine(tx *sql.Tx) error {
	stmts := []string{
		`ALTER TABLE worker_join_requests ADD COLUMN machine_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE worker_join_requests ADD COLUMN os TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE worker_join_requests ADD COLUMN arch TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE worker_join_requests ADD COLUMN version TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE worker_join_requests ADD COLUMN encoders TEXT NOT NULL DEFAULT '[]'`,
		`CREATE INDEX worker_join_requests_machine ON worker_join_requests(machine_id, state)`,
		`CREATE INDEX worker_join_requests_address ON worker_join_requests(address, created_at)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

// createWorkerNames is migration 24: the server names a joining worker Worker-001, Worker-002, … from
// a counter that only goes up, so a removed worker's number is never reused. Workers paired before this
// keep their names. The counter starts above any Worker-NNN name already in use.
func createWorkerNames(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE worker_name_counter (
		id   INTEGER PRIMARY KEY CHECK (id = 1),
		next INTEGER NOT NULL
	)`); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT name FROM workers WHERE name LIKE 'Worker-%'`)
	if err != nil {
		return err
	}
	next := 1
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(name, "Worker-")); err == nil && n >= next {
			next = n + 1
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO worker_name_counter(id, next) VALUES (1, ?)`, next)
	return err
}

// nextWorkerName takes the next Worker-NNN name inside tx. The counter moves in the same transaction
// as the worker row, so a join that fails leaves the number free.
func nextWorkerName(tx *sql.Tx) (string, error) {
	var n int
	if err := tx.QueryRow(`SELECT next FROM worker_name_counter WHERE id = 1`).Scan(&n); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE worker_name_counter SET next = ? WHERE id = 1`, n+1); err != nil {
		return "", err
	}
	return fmt.Sprintf("Worker-%03d", n), nil
}

// createWorkerLibraries is migration 20 (remote workers PR 2): the libraries a paired machine takes,
// each with the folder test's state and the probe in flight, and the libraries its page has already
// shown — so "New: …, not taken yet" is a library added since the worker's list was last saved.
func createWorkerLibraries(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE worker_libraries (
			worker_id    TEXT    NOT NULL,
			library_id   INTEGER NOT NULL,
			worker_path  TEXT    NOT NULL,
			mode         TEXT    NOT NULL CHECK (mode IN ('read', 'read_write')),
			test_state   TEXT    NOT NULL DEFAULT 'untested'
				CHECK (test_state IN ('untested', 'pending', 'ok', 'failed')),
			tested_at    INTEGER,
			test_message TEXT    NOT NULL DEFAULT '',
			probe_id     TEXT    NOT NULL DEFAULT '',
			PRIMARY KEY (worker_id, library_id)
		)`,
		// A library the worker's page has shown by saving a list: a library not here is new to it.
		`CREATE TABLE worker_library_seen (
			worker_id  TEXT    NOT NULL,
			library_id INTEGER NOT NULL,
			PRIMARY KEY (worker_id, library_id)
		)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func createPairing(tx *sql.Tx) error {
	// The code and every secret are kept as a hash: a copy of the database holds no working code.
	stmts := []string{
		`ALTER TABLE workers ADD COLUMN last_seen INTEGER`,
		`ALTER TABLE workers ADD COLUMN protocol TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE worker_pairings (
			id         TEXT PRIMARY KEY,
			code_hash  TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		// token is the plaintext the joining machine collects, then cleared by its first hello or when
		// the request runs out. The authority is worker_tokens' hash; this copy only survives while the
		// worker can still collect it.
		`CREATE TABLE worker_join_requests (
			id          TEXT PRIMARY KEY,
			pairing_id  TEXT NOT NULL,
			secret_hash TEXT NOT NULL,
			name        TEXT NOT NULL,
			address     TEXT NOT NULL,
			protocol    TEXT NOT NULL DEFAULT '',
			state       TEXT NOT NULL CHECK (state IN ('pending', 'allowed', 'denied')),
			worker_id   TEXT,
			token       TEXT NOT NULL DEFAULT '',
			created_at  INTEGER NOT NULL,
			expires_at  INTEGER NOT NULL
		)`,
		`CREATE INDEX worker_join_requests_pairing ON worker_join_requests(pairing_id, state)`,
		`CREATE TABLE worker_tokens (
			token_hash TEXT PRIMARY KEY,
			worker_id  TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX worker_tokens_worker ON worker_tokens(worker_id)`,
		// One row per refused code from one address: ten in fifteen minutes block it (L-REM-1).
		`CREATE TABLE worker_pairing_tries (
			address TEXT NOT NULL,
			at      INTEGER NOT NULL
		)`,
		`CREATE INDEX worker_pairing_tries_address ON worker_pairing_tries(address, at)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

// createRemovedTokens remembers the token of each removed worker, so a worker that comes back with it is told it was
// removed rather than given the answer for a token the server never had.
func createRemovedTokens(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE removed_worker_tokens (
		token_hash TEXT PRIMARY KEY,
		worker_id  TEXT NOT NULL,
		removed_at INTEGER NOT NULL
	)`)
	return err
}
