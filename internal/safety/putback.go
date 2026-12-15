// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// A job is put back when its latest replace-journal row is rolled_back: the original is at its name again and the
// converted file is gone. Only the latest row counts, so a job whose swap was made again after a put back is not.

// PutBackSQL is a SQL condition that is true for a job put back. jobRef is the jobs.id column of the query it is in.
func PutBackSQL(jobRef string) string {
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM replace_journal r WHERE r.job_id = %s AND r.state = 'rolled_back'
		AND r.id = (SELECT MAX(id) FROM replace_journal WHERE job_id = %s))`, jobRef, jobRef)
}

// ReplacedSQL is a SQL condition that is true for a job that replaced its original: its latest replace-journal row is
// done (the original is in the trash) or purged (the sweep removed it). Only such a job freed space. A next-to or
// folder save writes no journal row, so its original is still on disk; a swap still moving, needing attention or put
// back is not counted either (an under-count at worst). jobRef is the jobs.id column of the query it is in.
func ReplacedSQL(jobRef string) string {
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM replace_journal r WHERE r.job_id = %s AND r.state IN ('done', 'purged')
		AND r.id = (SELECT MAX(id) FROM replace_journal WHERE job_id = %s))`, jobRef, jobRef)
}

// ForJob is the latest replace-journal row of job id, with the time the row was last updated (the journal keeps seconds). ok is false for a job
// with no swap (a copy-style save, or a job not yet run).
func ForJob(ctx context.Context, db *store.DB, jobID int64) (row Row, updated time.Time, ok bool, err error) {
	var at int64
	var left sql.NullInt64
	err = db.Read().QueryRowContext(ctx, `SELECT id, job_id, original, trash, staged, final, state,
		orig_file_id, orig_size, orig_mtime, orig_ctime, orig_hash,
		new_file_id, new_size, new_mtime, new_hash, updated_at, left_at
		FROM replace_journal WHERE job_id = ? ORDER BY id DESC LIMIT 1`, jobID).
		Scan(&row.ID, &row.JobID, &row.Original, &row.Trash, &row.Staged, &row.Final, &row.State,
			&row.Orig.FileID, &row.Orig.Size, &row.Orig.MTime, &row.Orig.CTime, &row.Orig.Hash,
			&row.New.FileID, &row.New.Size, &row.New.MTime, &row.New.Hash, &at, &left)
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, time.Time{}, false, nil
	}
	if err != nil {
		return Row{}, time.Time{}, false, fmt.Errorf("read the swap of job %d: %w", jobID, err)
	}
	return row, time.Unix(at, 0).UTC(), true, nil
}
