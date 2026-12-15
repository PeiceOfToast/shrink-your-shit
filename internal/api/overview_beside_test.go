// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"
)

// besideFixture is the jobs fixture with two done smaller jobs: f.done (1000 to 400) saved next to its original, with
// no replace-journal row, and f.waiting (1000 to 300) that replaced its original. Both finished at the same time.
func besideFixture(t *testing.T) *jobsFixture {
	t.Helper()
	f := newJobsFixture(t)
	if err := f.e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state = 'done', outcome = 'smaller', size_before = 1000, size_after = 300,
			started_at = (SELECT started_at FROM jobs WHERE id = ?),
			finished_at = (SELECT finished_at FROM jobs WHERE id = ?) WHERE id = ?`, f.done, f.done, f.waiting)
		return err
	}); err != nil {
		t.Fatalf("make the replaced job: %v", err)
	}
	markReplaced(t, f.e, f.waiting)
	return f
}

// TestFreedBytesLeavesOutBesideResults (L-Q-10): only a job that replaced its original freed space. The beside job
// (600 saved on paper) is still converted, but the freed total, today, the chart's day and the
// library's saved bytes count only the replaced job's 700. The digest's half is TestDigestLeavesOutBesideResults.
func TestFreedBytesLeavesOutBesideResults(t *testing.T) {
	f := besideFixture(t)
	rec := f.get("/api/v2/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status %d, body %s", rec.Code, rec.Body)
	}
	var o struct {
		Converted struct {
			Total int `json:"total"`
		} `json:"converted"`
		Freed struct {
			TotalBytes int64 `json:"totalBytes"`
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
	if o.Converted.Total != 2 {
		t.Errorf("converted.total = %d; want 2 (a beside job is still converted)", o.Converted.Total)
	}
	if o.Freed.TotalBytes != 700 || o.Freed.TodayBytes != 700 {
		t.Errorf("freed total %d, today %d; want 700 and 700 (the replaced job only)", o.Freed.TotalBytes, o.Freed.TodayBytes)
	}
	today := o.Series.Days[len(o.Series.Days)-1]
	if today.FreedBytes == nil || *today.FreedBytes != 700 {
		t.Errorf("the chart's today freed = %v; want 700", today.FreedBytes)
	}
	// The average is how much smaller the new files came out, not freed space, so the beside job counts in it.
	if o.AvgShrink.Pct != 65 {
		t.Errorf("avgShrink.pct = %v; want 65 (1300 smaller of 2000 before, both conversions)", o.AvgShrink.Pct)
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
	if libs[0].SavedBytes != 700 || libs[0].SavedPct != 70 {
		t.Errorf("library saved = %d bytes, %v%%; want 700, 70 (the replaced job over its own 1000 before)",
			libs[0].SavedBytes, libs[0].SavedPct)
	}
}

// TestJobResultSaysOriginalLeftInPlace: result.originalLeftInPlace is true for the done smaller job saved next to its
// original, and false for the one that replaced it and for a failed job.
func TestJobResultSaysOriginalLeftInPlace(t *testing.T) {
	f := besideFixture(t)
	want := map[int64]bool{f.done: true, f.waiting: false, f.failed: false}
	for id, left := range want {
		rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", id))
		if rec.Code != http.StatusOK {
			t.Fatalf("job %d status %d, body %s", id, rec.Code, rec.Body)
		}
		var d struct {
			Job struct {
				Result map[string]any `json:"result"`
			} `json:"job"`
		}
		decodeInto(t, rec, &d)
		if got, ok := d.Job.Result["originalLeftInPlace"].(bool); !ok || got != left {
			t.Errorf("job %d result.originalLeftInPlace = %v; want %v", id, d.Job.Result["originalLeftInPlace"], left)
		}
	}
	rec := f.get("/api/v2/jobs")
	var page struct {
		Items []struct {
			ID     string         `json:"id"`
			Result map[string]any `json:"result"`
		} `json:"items"`
	}
	decodeInto(t, rec, &page)
	for _, it := range page.Items {
		if it.ID == fmt.Sprint(f.done) && it.Result["originalLeftInPlace"] != true {
			t.Errorf("the jobs list says originalLeftInPlace = %v for the beside job; want true", it.Result["originalLeftInPlace"])
		}
	}
}
