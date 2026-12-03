// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"database/sql"
	"net/http"
	"testing"
)

// TestOverviewNetsASmallerAndAReplacedBiggerJob: a smaller job (1000 to 400, 600 saved) and a bigger one the workflow
// replaced anyway (1000 to 1200, 200 more) give a freed total of 400: the bigger one counts negative.
func TestOverviewNetsASmallerAndAReplacedBiggerJob(t *testing.T) {
	f := newJobsFixture(t)
	if err := f.e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'done', outcome = 'bigger_replaced', size_before = 1000,
			size_after = 1200, finished_at = (SELECT finished_at FROM jobs WHERE id = ?) WHERE id = ?`, f.done, f.waiting)
		return err
	}); err != nil {
		t.Fatalf("make the bigger job: %v", err)
	}
	rec := f.get("/api/v2/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status %d, body %s", rec.Code, rec.Body)
	}
	var o struct {
		Freed struct {
			TotalBytes int64 `json:"totalBytes"`
		} `json:"freed"`
	}
	decodeInto(t, rec, &o)
	if o.Freed.TotalBytes != 400 {
		t.Errorf("freed total = %d; want 400 (600 saved less 200 bigger)", o.Freed.TotalBytes)
	}
}
