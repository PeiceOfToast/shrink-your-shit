// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"database/sql"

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
