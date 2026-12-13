// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// filterFixture is newJobsFixture plus a fourth job, finished by a remote worker, and queued dates that sit on the
// day edges the date filters must honour. Ids: 1 waiting, 2 failed (local), 3 done (local), 4 done (wk-remote).
type filterFixture struct {
	*jobsFixture
	lib, wf int64
}

func newFilterFixture(t *testing.T) *filterFixture {
	t.Helper()
	f := newJobsFixture(t)
	ctx := context.Background()
	var lib, wf int64
	if err := f.e.db.Read().QueryRowContext(ctx, `SELECT library_id, workflow_id FROM jobs WHERE id = ?`, f.done).
		Scan(&lib, &wf); err != nil {
		t.Fatalf("read the fixture's library and workflow: %v", err)
	}
	var fileID int64
	if err := f.e.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO files(library_id, rel_path, size, mtime, file_id) VALUES(?, ?, 1000, 1, ?)`,
			lib, "four.mkv", "fid-four.mkv")
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatalf("insert file four: %v", err)
	}
	remote, _, err := f.q.Enqueue(ctx, fileID, lib, wf, 1, filepath.Join(f.videos, "four.mkv"), "test")
	if err != nil {
		t.Fatalf("enqueue four: %v", err)
	}
	j, err := f.q.Claim(ctx, "wk-remote", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != remote {
		t.Fatalf("the remote worker claims the newest job: %+v, %v; want %d", j, err, remote)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400,
		OutputPath: filepath.Join(f.videos, "four-shrunk.mkv"),
	}); err != nil {
		t.Fatalf("finish the remote job: %v", err)
	}
	queued := map[int64]time.Time{
		f.waiting: time.Date(2026, 3, 10, 23, 59, 0, 0, time.Local),
		f.failed:  time.Date(2026, 3, 11, 0, 0, 0, 0, time.Local),
		f.done:    time.Date(2026, 3, 9, 12, 0, 0, 0, time.Local),
		remote:    time.Date(2026, 3, 11, 23, 59, 59, 0, time.Local),
	}
	if err := f.e.db.Tx(ctx, func(tx *sql.Tx) error {
		for id, at := range queued {
			if _, err := tx.Exec(`UPDATE jobs SET queued_at = ? WHERE id = ?`, at.UnixMilli(), id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("set queued times: %v", err)
	}
	return &filterFixture{jobsFixture: f, lib: lib, wf: wf}
}

// wantIDs asks the list at path and checks which job ids it shows, newest first.
func (f *filterFixture) wantIDs(t *testing.T, path string, want ...string) jobsPageJSON {
	t.Helper()
	rec := f.get(path)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body.String())
	}
	var page jobsPageJSON
	decodeInto(t, rec, &page)
	if want == nil {
		want = []string{}
	}
	got := []string{}
	for _, it := range page.Items {
		got = append(got, it.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: ids %v, want %v", path, got, want)
	}
	return page
}

func TestJobsFilterByWorker(t *testing.T) {
	f := newFilterFixture(t)
	f.wantIDs(t, "/api/v2/jobs?worker=wk-remote", "4")
	// This computer's jobs only: the remote job is not one, and the waiting job has no worker yet.
	f.wantIDs(t, "/api/v2/jobs?worker=local", "3", "2")
	f.wantIDs(t, "/api/v2/jobs?worker=local&state=failed", "2")
	f.wantIDs(t, "/api/v2/jobs?worker=nobody-has-this")
	// No worker filter shows the waiting job too.
	f.wantIDs(t, "/api/v2/jobs", "4", "3", "2", "1")
}

// A job retried on one worker and finished on another shows under the one that finished it, its latest attempt, and
// not under the first.
func TestJobsFilterFollowsTheLatestAttempt(t *testing.T) {
	f := newFilterFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "wk-a", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("worker A claims the waiting job: %+v, %v; want %d", j, err, f.waiting)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{Verdict: jobs.VerdictRetry, Reason: "lost the source"}); err != nil {
		t.Fatalf("send the job back to retry: %v", err)
	}
	if err := f.e.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET next_try_at = 0 WHERE id = ?`, j.ID)
		return err
	}); err != nil {
		t.Fatalf("make the retry due: %v", err)
	}
	k, err := f.q.Claim(ctx, "wk-b", jobs.ClaimOptions{})
	if err != nil || k == nil || k.ID != j.ID {
		t.Fatalf("worker B claims the retried job: %+v, %v; want %d", k, err, j.ID)
	}
	if err := f.q.Finish(ctx, k.ID, k.Attempt, jobs.Result{Verdict: jobs.VerdictDone, Outcome: "smaller",
		SizeBefore: 1000, SizeAfter: 500, OutputPath: filepath.Join(f.videos, "one-shrunk.mkv")}); err != nil {
		t.Fatalf("worker B finishes it: %v", err)
	}
	id := fmt.Sprint(j.ID)
	f.wantIDs(t, "/api/v2/jobs?worker=wk-b", id)
	f.wantIDs(t, "/api/v2/jobs?worker=wk-a")
}

func TestJobsFilterByLibraryAndWorkflow(t *testing.T) {
	f := newFilterFixture(t)
	all := []string{"4", "3", "2", "1"}
	f.wantIDs(t, fmt.Sprintf("/api/v2/jobs?library=%d", f.lib), all...)
	f.wantIDs(t, fmt.Sprintf("/api/v2/jobs?workflow=%d", f.wf), all...)
	// A well-formed id nobody has is an empty list, not an error.
	f.wantIDs(t, "/api/v2/jobs?library=999999")
	f.wantIDs(t, "/api/v2/jobs?workflow=999999")
}

func TestJobsFilterByQueuedDate(t *testing.T) {
	f := newFilterFixture(t)
	// The fixture's queued days: 1 on the 10th at 23:59, 2 on the 11th at 00:00, 3 on the 9th, 4 on the 11th at 23:59:59.
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-10&to=2026-03-10", "1")
	// to covers its whole day: 4 (23:59:59 on the 11th) is in for from=to=the 11th, and 2 (00:00 the next day) is out
	// of to=the 10th.
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-11&to=2026-03-11", "4", "2")
	f.wantIDs(t, "/api/v2/jobs?to=2026-03-10", "3", "1")
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-11", "4", "2")
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-12")
}

// The days are the server's own, not UTC's: in a zone five hours behind UTC, a job queued at 23:59 on the 10th (04:59
// UTC on the 11th) is still on the 10th. CI runs in UTC, where the two readings agree, so this test moves the zone.
// No test in this package runs in parallel, so swapping time.Local is safe here.
func TestJobsFilterDaysAreTheServersZone(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("UTC-5", -5*60*60)
	t.Cleanup(func() { time.Local = old })
	f := newFilterFixture(t)
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-10&to=2026-03-10", "1")
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-11&to=2026-03-11", "4", "2")
}

func TestJobsFilterCombined(t *testing.T) {
	f := newFilterFixture(t)
	f.wantIDs(t, "/api/v2/jobs?worker=local&to=2026-03-11", "3", "2")
	f.wantIDs(t, "/api/v2/jobs?worker=wk-remote&from=2026-03-11", "4")
	f.wantIDs(t, fmt.Sprintf("/api/v2/jobs?library=%d&workflow=999999", f.lib))
	f.wantIDs(t, fmt.Sprintf("/api/v2/jobs?library=%d&worker=local&from=2026-03-11&to=2026-03-11", f.lib), "2")
}

func TestJobsFilterCountsFollowFiltersNotState(t *testing.T) {
	f := newFilterFixture(t)
	unfiltered := f.wantIDs(t, "/api/v2/jobs", "4", "3", "2", "1")
	if unfiltered.Counts.Waiting != 1 || unfiltered.Counts.Done != 2 {
		t.Fatalf("unfiltered counts %+v; want waiting 1, done 2", unfiltered.Counts)
	}
	// Under worker=local the waiting job and the remote job drop out of the counts, whatever state tab is open.
	for _, path := range []string{"/api/v2/jobs?worker=local", "/api/v2/jobs?worker=local&state=done"} {
		rec := f.get(path)
		var page jobsPageJSON
		decodeInto(t, rec, &page)
		if page.Counts.All != 2 || page.Counts.Waiting != 0 || page.Counts.Done != 1 || page.Counts.Failed != 1 {
			t.Errorf("%s counts %+v; want all 2, waiting 0, done 1, failed 1", path, page.Counts)
		}
	}
	f.wantIDs(t, "/api/v2/jobs?worker=local&state=done", fmt.Sprint(f.done))
}

func TestJobsFilterRejectsMalformedValues(t *testing.T) {
	f := newFilterFixture(t)
	for _, tc := range []struct{ path, field string }{
		{"/api/v2/jobs?library=abc", "library"},
		{"/api/v2/jobs?library=0", "library"},
		{"/api/v2/jobs?library=-2", "library"},
		{"/api/v2/jobs?workflow=x", "workflow"},
		{"/api/v2/jobs?from=2026-02-30", "from"},
		{"/api/v2/jobs?from=10/03/2026", "from"},
		{"/api/v2/jobs?to=nope", "to"},
		{"/api/v2/jobs?from=2026-03-12&to=2026-03-10", "from"},
	} {
		rec := f.get(tc.path)
		code, _, raw := errorBody(t, rec)
		field, _ := raw["field"].(string)
		if rec.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.field {
			t.Errorf("%s: %d %s field %q; want 400 invalid_request on %s", tc.path, rec.Code, code, field, tc.field)
		}
	}
}

func TestJobsFilterCursorKeepsFilters(t *testing.T) {
	f := newFilterFixture(t)
	first := f.wantIDs(t, "/api/v2/jobs?from=2026-03-11&to=2026-03-11&limit=1", "4")
	if first.Next == nil {
		t.Fatal("the first page has a next cursor")
	}
	// The next page of the same dates is job 2. Without the filters the cursor would give job 3 (queued the 9th).
	f.wantIDs(t, "/api/v2/jobs?from=2026-03-11&to=2026-03-11&limit=1&cursor="+*first.Next, "2")
}

// A job that failed on a worker and waits to retry is waiting now: it matches no worker filter, though its last
// attempt ran there, and the no-filter list still shows it.
func TestJobsFilterHidesRetryingJob(t *testing.T) {
	f := newFilterFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "wk-retry", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("the retry worker claims the waiting job: %+v, %v; want %d", j, err, f.waiting)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictRetry, Reason: "the worker lost its disk", NextAction: "Try again.",
	}); err != nil {
		t.Fatalf("finish the retry: %v", err)
	}
	f.wantIDs(t, "/api/v2/jobs?worker=wk-retry")
	f.wantIDs(t, "/api/v2/jobs", "4", "3", "2", "1")
}

// The job panel's previous/next walk the filtered list: neighbours takes the list's filters, with its rules.
func TestJobNeighboursFollowTheListFilters(t *testing.T) {
	f := newFilterFixture(t)
	type pair struct {
		Prev *string `json:"prev"`
		Next *string `json:"next"`
	}
	str := func(p *string) string {
		if p == nil {
			return "-"
		}
		return *p
	}
	for _, tc := range []struct{ path, prev, next string }{
		// Unfiltered, 3 sits between 4 and 2.
		{"/api/v2/jobs/3/neighbours", "4", "2"},
		// This computer's jobs are 3 and 2: the remote 4 is not above 3.
		{"/api/v2/jobs/3/neighbours?worker=local", "-", "2"},
		// Queued on 03-11 are 4 and 2: the waiting 1 (03-10) is not below 2.
		{"/api/v2/jobs/2/neighbours?from=2026-03-11&to=2026-03-11", "4", "-"},
		{fmt.Sprintf("/api/v2/jobs/2/neighbours?library=%d&workflow=%d", f.lib, f.wf), "3", "1"},
		// State and a filter together: done on this computer is 3 alone.
		{"/api/v2/jobs/3/neighbours?state=done&worker=local", "-", "-"},
	} {
		rec := f.get(tc.path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d: %s", tc.path, rec.Code, rec.Body.String())
			continue
		}
		var n pair
		decodeInto(t, rec, &n)
		if str(n.Prev) != tc.prev || str(n.Next) != tc.next {
			t.Errorf("%s: prev %s next %s, want %s %s", tc.path, str(n.Prev), str(n.Next), tc.prev, tc.next)
		}
	}
	// A job the filter leaves out is not in that list.
	rec := f.get("/api/v2/jobs/4/neighbours?worker=local")
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "job_not_found" {
		t.Errorf("remote job under worker=local: %d %s; want 404 job_not_found", rec.Code, code)
	}
	// A bad filter value is refused as the list refuses it.
	for _, tc := range []struct{ q, field string }{
		{"library=abc", "library"}, {"to=nope", "to"}, {"from=2026-03-12&to=2026-03-10", "from"},
	} {
		rec := f.get("/api/v2/jobs/3/neighbours?" + tc.q)
		code, _, raw := errorBody(t, rec)
		field, _ := raw["field"].(string)
		if rec.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.field {
			t.Errorf("neighbours?%s: %d %s field %q; want 400 invalid_request on %s", tc.q, rec.Code, code, field, tc.field)
		}
	}
}
