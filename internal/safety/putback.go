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

// PutBacks returns every job put back, with the time the copy left (the journal's left_at, read as a time). A job put
// back with no left_at time is given the zero time.
func PutBacks(ctx context.Context, db *store.DB) (map[int64]time.Time, error) {
	rows, err := db.Read().QueryContext(ctx, `SELECT r.job_id, r.left_at FROM replace_journal r
		WHERE r.state = 'rolled_back' AND r.id = (SELECT MAX(id) FROM replace_journal WHERE job_id = r.job_id)`)
	if err != nil {
		return nil, fmt.Errorf("read the put backs: %w", err)
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id int64
		var left sql.NullInt64
		if err := rows.Scan(&id, &left); err != nil {
			return nil, err
		}
		var at time.Time
		if left.Valid {
			at = time.Unix(left.Int64, 0).UTC()
		}
		out[id] = at
	}
	return out, rows.Err()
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
