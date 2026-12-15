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
	// Both swaps replaced their originals; a save next to the original frees nothing (TestFreedBytesLeavesOutBesideResults).
	markReplaced(t, f.e, f.done)
	markReplaced(t, f.e, f.waiting)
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

// TestBiggerReplacedNetsEveryFreedFigure: the smaller job saves 600 and the one replaced anyway costs 200, so every
// figure that sums saving reads the net: today 400, the day in the chart 400, the week's shrink 400 of 2000 (20%), and
// the library's saved bytes and percent the same. A bigger job that was kept counts nothing (its outcome is not summed).
func TestBiggerReplacedNetsEveryFreedFigure(t *testing.T) {
	f := newJobsFixture(t)
	if err := f.e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'done', outcome = 'bigger_replaced', size_before = 1000,
			size_after = 1200, finished_at = (SELECT finished_at FROM jobs WHERE id = ?) WHERE id = ?`, f.done, f.waiting)
		return err
	}); err != nil {
		t.Fatalf("make the bigger job: %v", err)
	}
	// Both swaps replaced their originals; a save next to the original frees nothing (TestFreedBytesLeavesOutBesideResults).
	markReplaced(t, f.e, f.done)
	markReplaced(t, f.e, f.waiting)
	rec := f.get("/api/v2/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status %d, body %s", rec.Code, rec.Body)
	}
	var o struct {
		Freed struct {
			TodayBytes int64 `json:"todayBytes"`
		} `json:"freed"`
		AvgShrink struct {
			Pct float64 `json:"pct"`
		} `json:"avgShrink"`
		Series struct {
			Days []seriesDay `json:"days"`
		} `json:"series"`
	}
	decodeInto(t, rec, &o)
	if o.Freed.TodayBytes != 400 {
		t.Errorf("today's freed = %d; want 400 (600 saved less 200 bigger)", o.Freed.TodayBytes)
	}
	today := o.Series.Days[len(o.Series.Days)-1]
	if today.FreedBytes == nil || *today.FreedBytes != 400 {
		t.Errorf("the chart's today freed = %v; want 400", today.FreedBytes)
	}
	if o.AvgShrink.Pct != 20 {
		t.Errorf("avgShrink.pct = %v; want 20 (400 saved of 2000 before)", o.AvgShrink.Pct)
	}

	lrec := f.get("/api/v2/libraries")
	if lrec.Code != http.StatusOK {
		t.Fatalf("libraries status %d, body %s", lrec.Code, lrec.Body)
	}
	var libs []struct {
		SavedBytes int64   `json:"savedBytes"`
		SavedPct   float64 `json:"savedPct"`
	}
	decodeInto(t, lrec, &libs)
	if len(libs) == 0 {
		t.Fatal("no libraries")
	}
	if libs[0].SavedBytes != 400 || libs[0].SavedPct != 20 {
		t.Errorf("library saved = %d bytes, %v%%; want 400, 20 (the net of both jobs over their 2000 before)",
			libs[0].SavedBytes, libs[0].SavedPct)
	}
}
