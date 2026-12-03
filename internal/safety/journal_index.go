// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"database/sql"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Migration 22 indexes the journal by job. The jobs list reads each job's latest journal row with a correlated
// MAX(id) per job, and the put-back check does the same, so without it both scan the whole journal for every job.
func init() {
	store.Register(store.Migration{Version: 22, Name: "replace-journal-job-index", Up: addJournalJobIndex})
}

// A store with no journal table has no swaps to index, so there is nothing to do there.
func addJournalJobIndex(tx *sql.Tx) error {
	var tables int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'replace_journal'`).Scan(&tables); err != nil {
		return err
	}
	if tables == 0 {
		return nil
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS replace_journal_job ON replace_journal(job_id)`)
	return err
}
