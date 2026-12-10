// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// jobsFixture is a signed-in server with three jobs in the store: the oldest done (smaller), the next failed, and
// the newest still waiting. Their files sit in one library that runs the Shrink workflow.
type jobsFixture struct {
	e       *env
	q       *jobs.Queue
	videos  string // the library folder; a golden shows it as /videos
	cookie  *http.Cookie
	done    int64 // the done job's id
	failed  int64
	waiting int64
}

func newJobsFixture(t *testing.T) *jobsFixture {
	t.Helper()
	e := newEnv(t, true)
	cookie := e.setup()
	ctx := context.Background()
	videos := t.TempDir() // a library may not sit inside the app's data folder
	lib, err := library.NewCatalog(e.db).AddLibrary(ctx, library.NewLibrary{Name: "Clips", Path: videos})
	if err != nil {
		t.Fatalf("add library: %v", err)
	}
	var fileIDs []int64
	for _, name := range []string{"one.mkv", "two.mkv", "three.mkv"} {
		var id int64
		if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
			res, err := tx.Exec(`INSERT INTO files(library_id, rel_path, size, mtime, file_id) VALUES(?, ?, 1000, 1, ?)`,
				lib.ID, name, "fid-"+name)
			if err != nil {
				return err
			}
			id, err = res.LastInsertId()
			return err
		}); err != nil {
			t.Fatalf("insert file %s: %v", name, err)
		}
		fileIDs = append(fileIDs, id)
	}
	flows := flow.Open(e.db)
	wf, _, err := flows.CreateFromStarter(ctx, "shrink-videos", "Shrink")
	if err != nil {
		t.Fatalf("save workflow: %v", err)
	}
	q := jobs.New(jobs.Options{DB: e.db, Bus: e.bus, Clock: e.clock.Now})
	e.srv.Jobs(q, library.NewCatalog(e.db), flows, e.bus, nil)

	f := &jobsFixture{e: e, cookie: cookie, videos: videos, q: q}
	var ids []int64
	for i, name := range []string{"one.mkv", "two.mkv", "three.mkv"} {
		id, _, err := q.Enqueue(ctx, fileIDs[i], lib.ID, wf, 1, filepath.Join(videos, name), "test")
		if err != nil {
			t.Fatalf("enqueue %s: %v", name, err)
		}
		ids = append(ids, id)
	}
	// Ids are 1 (one.mkv), 2 (two.mkv), 3 (three.mkv). Claim hands out the newest first, so the first claim is
	// done, the second failed, and the oldest (one.mkv) stays waiting.
	j, err := q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the newest job: %+v, %v", j, err)
	}
	if err := q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400, OutputPath: filepath.Join(videos, "three-shrunk.mkv"),
	}); err != nil {
		t.Fatalf("finish done: %v", err)
	}
	f.done = j.ID
	j, err = q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the second job: %+v, %v", j, err)
	}
	if err := q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictFail, Reason: "the encoder stopped", FailedStep: "encode",
		NextAction: "Try again; if it fails again, pick another workflow.",
	}); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	f.failed = j.ID
	f.waiting = ids[0]
	if f.done != ids[2] || f.failed != ids[1] {
		t.Fatalf("claim order: done %d failed %d; want %d and %d", f.done, f.failed, ids[2], ids[1])
	}
	return f
}

func (f *jobsFixture) get(path string) *httptest.ResponseRecorder {
	f.e.t.Helper()
	return f.e.do(http.MethodGet, path, "", map[string]string{"Cookie": f.cookie.String()}, false)
}

func decodeInto(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("body is not the shape: %v\n%s", err, rec.Body.String())
	}
}

func TestJobsListNeedsSignIn(t *testing.T) {
	f := newJobsFixture(t)
	for _, path := range []string{"/api/v2/jobs", fmt.Sprintf("/api/v2/jobs/%d", f.done), fmt.Sprintf("/api/v2/jobs/%d/neighbours", f.done)} {
		rec := f.e.do(http.MethodGet, path, "", nil, false)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d, want 401", path, rec.Code)
		}
	}
}

func TestJobsListShowsCountsAndRows(t *testing.T) {
	f := newJobsFixture(t)
	rec := f.get("/api/v2/jobs")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Counts map[string]int `json:"counts"`
		Items  []struct {
			ID, State, File, Library, Workflow string
			Result                             struct {
				SizeBefore int64   `json:"sizeBefore"`
				SizeAfter  *int64  `json:"sizeAfter"`
				Outcome    *string `json:"outcome"`
				FailedStep *string `json:"failedStep"`
				Reason     *string `json:"reason"`
				Warnings   int     `json:"warnings"`
			} `json:"result"`
		} `json:"items"`
		Next *string `json:"next"`
	}
	decodeInto(t, rec, &page)
	if page.Counts["all"] != 3 || page.Counts["waiting"] != 1 || page.Counts["done"] != 1 || page.Counts["failed"] != 1 {
		t.Errorf("counts = %v, want all 3, waiting 1, done 1, failed 1", page.Counts)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(page.Items))
	}
	// Newest first: done (three.mkv), failed (two.mkv), waiting (one.mkv).
	top := page.Items[0]
	if top.ID != fmt.Sprint(f.done) || top.State != "done" || top.File != "three.mkv" || top.Library != "Clips" || top.Workflow != "Shrink" {
		t.Errorf("top row = %+v; want the done three.mkv in Clips, Shrink", top)
	}
	if top.Result.SizeBefore != 1000 || top.Result.SizeAfter == nil || *top.Result.SizeAfter != 400 ||
		top.Result.Outcome == nil || *top.Result.Outcome != "smaller" {
		t.Errorf("done row result = %+v; want 1000 -> 400, smaller", top.Result)
	}
	failed := page.Items[1]
	if failed.ID != fmt.Sprint(f.failed) || failed.State != "failed" || failed.Result.FailedStep == nil ||
		*failed.Result.FailedStep != "encode" || failed.Result.Reason == nil {
		t.Errorf("failed row = %+v; want failed, failedStep encode, a reason", failed)
	}
	if failed.Result.Outcome == nil || *failed.Result.Outcome != "failed" {
		t.Errorf("failed row outcome = %v; want failed so the page shows its reason", failed.Result.Outcome)
	}
	if page.Items[2].ID != fmt.Sprint(f.waiting) || page.Items[2].State != "waiting" {
		t.Errorf("last row = %+v; want the waiting one.mkv", page.Items[2])
	}
	if page.Next != nil {
		t.Errorf("next = %q on a short page; want null", *page.Next)
	}
}

// A waiting job says why it has not started: the gate's fresh answer names the short disk, and with space back the
// row says nothing. The gate is the worker's own, driven here against the fixture's library.
func TestJobsListShowsWhyAWaitingJobWaitsForSpace(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	dataFree := uint64(40 << 30)
	libFree := uint64(40 << 30)
	sp := &worker.Space{
		DataDir: t.TempDir(),
		Free: func(path string) (uint64, error) {
			if path == f.videos {
				return libFree, nil
			}
			return dataFree, nil
		},
	}
	f.e.srv.Jobs(f.q, library.NewCatalog(f.e.db), flow.Open(f.e.db), f.e.bus, sp)
	waitingReason := func() *string {
		t.Helper()
		var page struct {
			Items []struct {
				State  string
				Result struct {
					Reason *string `json:"reason"`
				} `json:"result"`
			} `json:"items"`
		}
		decodeInto(t, f.get("/api/v2/jobs?state=waiting"), &page)
		if len(page.Items) != 1 {
			t.Fatalf("waiting items = %d, want 1", len(page.Items))
		}
		return page.Items[0].Result.Reason
	}
	if _, stopAll := sp.Gate(ctx, f.e.db); stopAll {
		t.Fatalf("the gate stopped every job with 40 GB free")
	}
	if got := waitingReason(); got != nil {
		t.Fatalf("reason with enough space = %q; want none", *got)
	}
	libFree = 8 << 30
	if libs, stopAll := sp.Gate(ctx, f.e.db); stopAll || len(libs) != 0 {
		t.Fatalf("gate with 8 GB free = libs %v, stopAll %v; want the library held", libs, stopAll)
	}
	const sentence = "Waiting: only 8 GB free on the library's disk."
	if got := waitingReason(); got == nil || *got != sentence {
		t.Fatalf("reason = %v; want %q", got, sentence)
	}
	libFree = 40 << 30
	if libs, _ := sp.Gate(ctx, f.e.db); len(libs) != 1 {
		t.Fatalf("gate with space back = libs %v; want the library to take jobs", libs)
	}
	if got := waitingReason(); got != nil {
		t.Fatalf("reason with space back = %q; want none", *got)
	}
	// A short data disk holds every job, whatever library it is in, so its sentence wins over the library's.
	dataFree = 6 << 30
	if libs, stopAll := sp.Gate(ctx, f.e.db); !stopAll || len(libs) != 0 {
		t.Fatalf("gate with a short data disk = libs %v, stopAll %v; want every job stopped", libs, stopAll)
	}
	const dataSentence = "Waiting: only 6 GB free on the data disk."
	if got := waitingReason(); got == nil || *got != dataSentence {
		t.Fatalf("reason on a short data disk = %v; want %q", got, dataSentence)
	}
	dataFree = 40 << 30
	if _, stopAll := sp.Gate(ctx, f.e.db); stopAll {
		t.Fatalf("gate still stops every job with the data disk free again")
	}
	if got := waitingReason(); got != nil {
		t.Fatalf("reason after the data disk recovered = %q; want none", *got)
	}
}

// A skipped job says why in the list: the sentence flow wrote is result.reason, and result.outcome names
// the ending so the page can pick the skip line (page 02's Result column).
func TestJobsListShowsASkippedJobsReason(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	const sentence = "The file has more than one name, so it is left alone."
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictSkip, SkipReason: "file.shared", Reason: sentence,
	}); err != nil {
		t.Fatalf("finish skipped: %v", err)
	}
	var page struct {
		Items []struct {
			State  string
			Result struct {
				Outcome *string `json:"outcome"`
				Reason  *string `json:"reason"`
			} `json:"result"`
		} `json:"items"`
	}
	rec := f.get("/api/v2/jobs?state=skipped")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	decodeInto(t, rec, &page)
	if len(page.Items) != 1 {
		t.Fatalf("skipped items = %d, want 1", len(page.Items))
	}
	got := page.Items[0]
	if got.State != "skipped" {
		t.Errorf("state = %q, want skipped", got.State)
	}
	if got.Result.Reason == nil || *got.Result.Reason != sentence {
		t.Errorf("result.reason = %v; want the sentence %q", got.Result.Reason, sentence)
	}
	if got.Result.Outcome == nil || *got.Result.Outcome != "skipped" {
		t.Errorf("result.outcome = %v; want %q so the page picks the skip line", got.Result.Outcome, "skipped")
	}
}

// A claimed retry starts clean: the last attempt's reason and failed step go with the claim, so the running item
// shows neither. job_attempts keeps that attempt's own failure; the row is the new attempt's.
func TestJobsListShowsNoReasonWhileARetryRuns(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictRetry, Reason: "the encoder stopped", Code: "encoder_failed", FailedStep: "encode",
	}); err != nil {
		t.Fatalf("finish the may-pass: %v", err)
	}
	f.e.clock.Advance(time.Hour) // past the retry wait
	j, err = f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("claim the retry: %+v, %v", j, err)
	}
	var page struct {
		Items []struct {
			State  string
			Result struct {
				Reason     *string `json:"reason"`
				FailedStep *string `json:"failedStep"`
			} `json:"result"`
		} `json:"items"`
	}
	decodeInto(t, f.get("/api/v2/jobs?state=running"), &page)
	if len(page.Items) != 1 || page.Items[0].State != "running" {
		t.Fatalf("running items = %+v; want the claimed retry", page.Items)
	}
	if got := page.Items[0].Result.Reason; got != nil {
		t.Errorf("reason while the retry runs = %q; want none", *got)
	}
	if got := page.Items[0].Result.FailedStep; got != nil {
		t.Errorf("failedStep while the retry runs = %q; want none", *got)
	}
}

func TestJobsListFiltersAndRefusesBadInput(t *testing.T) {
	f := newJobsFixture(t)
	rec := f.get("/api/v2/jobs?state=done")
	var page struct {
		Items []map[string]any `json:"items"`
	}
	decodeInto(t, rec, &page)
	if rec.Code != http.StatusOK || len(page.Items) != 1 {
		t.Fatalf("state=done: %d, %d items; want 200 with one", rec.Code, len(page.Items))
	}
	// A waiting job shows in the waiting list.
	decodeInto(t, f.get("/api/v2/jobs?state=waiting"), &page)
	if len(page.Items) != 1 {
		t.Errorf("state=waiting: %d items, want 1", len(page.Items))
	}
	for _, tc := range []struct{ path, field string }{
		{"/api/v2/jobs?state=cancelled", "state"},
		{"/api/v2/jobs?limit=0", "limit"},
		{"/api/v2/jobs?limit=501", "limit"},
		{"/api/v2/jobs?cursor=abc", "cursor"},
	} {
		rec := f.get(tc.path)
		code, _, raw := errorBody(t, rec)
		field, _ := raw["field"].(string)
		if rec.Code != http.StatusBadRequest || code != "invalid_request" || field != tc.field {
			t.Errorf("%s: %d %s field %q; want 400 invalid_request on %s", tc.path, rec.Code, code, field, tc.field)
		}
	}
}

func TestJobsListPages(t *testing.T) {
	f := newJobsFixture(t)
	var first struct {
		Items []map[string]any `json:"items"`
		Next  *string          `json:"next"`
	}
	decodeInto(t, f.get("/api/v2/jobs?limit=2"), &first)
	if len(first.Items) != 2 || first.Next == nil {
		t.Fatalf("first page = %d items, next %v; want 2 and a cursor", len(first.Items), first.Next)
	}
	var second struct {
		Items []map[string]any `json:"items"`
		Next  *string          `json:"next"`
	}
	decodeInto(t, f.get("/api/v2/jobs?limit=2&cursor="+*first.Next), &second)
	if len(second.Items) != 1 || second.Next != nil {
		t.Errorf("second page = %d items, next %v; want 1 and no cursor", len(second.Items), second.Next)
	}
}

func TestJobGetOneAndNotFound(t *testing.T) {
	f := newJobsFixture(t)
	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", f.failed))
	var j struct {
		Job struct {
			ID, State string
			Result    struct {
				FailedStep *string `json:"failedStep"`
			} `json:"result"`
		} `json:"job"`
		Failure *struct {
			Step        string `json:"step"`
			NextAction  string `json:"nextAction"`
			ActionLabel string `json:"actionLabel"`
		} `json:"failure"`
		Steps []any `json:"steps"`
	}
	decodeInto(t, rec, &j)
	if rec.Code != http.StatusOK || j.Job.ID != fmt.Sprint(f.failed) || j.Job.State != "failed" {
		t.Errorf("get failed job = %d %+v; want 200 failed", rec.Code, j.Job)
	}
	if j.Failure == nil || j.Failure.Step != "encode" {
		t.Errorf("failure = %+v; want step encode", j.Failure)
	}
	// The button text is short; the next-step sentence is its own field (it was shown twice, ui-shop 11-27).
	if j.Failure != nil && (j.Failure.ActionLabel != "Retry" || (j.Failure.NextAction != "" && j.Failure.ActionLabel == j.Failure.NextAction)) {
		t.Errorf("failure actionLabel = %q (nextAction %q); want the button text Retry", j.Failure.ActionLabel, j.Failure.NextAction)
	}
	for _, path := range []string{"/api/v2/jobs/999999", "/api/v2/jobs/abc", "/api/v2/jobs/0"} {
		rec := f.get(path)
		if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "job_not_found" {
			t.Errorf("%s: %d %s; want 404 job_not_found", path, rec.Code, code)
		}
	}
}

func TestJobNeighbours(t *testing.T) {
	f := newJobsFixture(t)
	var n struct {
		Prev *string `json:"prev"`
		Next *string `json:"next"`
	}
	// The failed job sits between the done job above it and the waiting job below.
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/neighbours", f.failed)), &n)
	if n.Prev == nil || *n.Prev != fmt.Sprint(f.done) || n.Next == nil || *n.Next != fmt.Sprint(f.waiting) {
		t.Errorf("neighbours of failed = prev %v next %v; want done above, waiting below", n.Prev, n.Next)
	}
	// In the done list the done job has no neighbours.
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/neighbours?state=done", f.done)), &n)
	if n.Prev != nil || n.Next != nil {
		t.Errorf("neighbours of done in the done list = %v %v; want none", n.Prev, n.Next)
	}
	// A job that is not in the list shown is a 404.
	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d/neighbours?state=done", f.waiting))
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "job_not_found" {
		t.Errorf("waiting job in the done list: %d %s; want 404 job_not_found", rec.Code, code)
	}
}

func TestJobLogIsOldestFirstAndHistoryKeepsLifecycle(t *testing.T) {
	f := newJobsFixture(t)
	var log []struct {
		Seq   int64   `json:"seq"`
		Kind  string  `json:"kind"`
		Level string  `json:"level"`
		JobID *string `json:"jobId"`
	}
	// The event store commits on the sink's own flush, so the log can trail an Emit by a moment. Poll for it.
	var rec *httptest.ResponseRecorder
	deadline := time.Now().Add(3 * time.Second)
	for {
		rec = f.get(fmt.Sprintf("/api/v2/jobs/%d/events", f.done))
		log = nil
		decodeInto(t, rec, &log)
		if len(log) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rec.Code != http.StatusOK || len(log) == 0 {
		t.Fatalf("job log: %d with %d lines; want 200 with lines", rec.Code, len(log))
	}
	sawQueued := false
	for i, e := range log {
		if e.JobID == nil || *e.JobID != fmt.Sprint(f.done) {
			t.Errorf("line %d jobId = %v; want %d", i, e.JobID, f.done)
		}
		if i > 0 && e.Seq <= log[i-1].Seq {
			t.Errorf("line %d seq %d is not after %d", i, e.Seq, log[i-1].Seq)
		}
		if e.Kind == "queued" {
			sawQueued = true
		}
	}
	if !sawQueued {
		t.Error("the log has no queued line")
	}

	var hist []struct {
		Time, Level, Text string
	}
	rec = f.get(fmt.Sprintf("/api/v2/jobs/%d/history", f.done))
	decodeInto(t, rec, &hist)
	if rec.Code != http.StatusOK || len(hist) == 0 {
		t.Fatalf("history: %d with %d lines; want 200 with lines", rec.Code, len(hist))
	}
	for _, h := range hist {
		if h.Level == "debug" || h.Time == "" {
			t.Errorf("history line %+v; want no debug lines and a time", h)
		}
	}

	for _, path := range []string{"/api/v2/jobs/999999/events", "/api/v2/jobs/999999/history", "/api/v2/jobs/abc/events"} {
		rec := f.get(path)
		if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "job_not_found" {
			t.Errorf("%s: %d %s; want 404 job_not_found", path, rec.Code, code)
		}
	}
	if rec := f.e.do(http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d/events", f.done), "", nil, false); rec.Code != http.StatusUnauthorized {
		t.Errorf("log without a session: %d, want 401", rec.Code)
	}
}

// A step's duration is the time the step itself worked, which its end carries, and the worker is the one that ran
// the job's attempt.
func TestJobDetailHasStepDurationsAndWorker(t *testing.T) {
	f := newJobsFixture(t)
	setRunStartedAt(t, f.e, f.done, stepTimesRecordedFrom.Add(time.Hour))
	bus := f.e.bus
	if err := bus.Emit(events.Event{JobID: f.done, Attempt: 1, Kind: events.KindStepStart, Level: events.LevelInfo,
		StepIndex: 1, StepName: "Video", Message: "1. Video"}); err != nil {
		t.Fatal(err)
	}
	f.e.clock.Advance(2 * time.Second)
	// The ends are written together when the run finishes, so the end's own time is not the step's duration:
	// the end says how long the step worked.
	f.e.clock.Advance(5 * time.Second)
	if err := bus.Emit(events.Event{JobID: f.done, Attempt: 1, Kind: events.KindStepEnd, Level: events.LevelInfo,
		StepIndex: 1, StepName: "Video", DurationMS: 2000}); err != nil {
		t.Fatal(err)
	}
	shiftEventsAfterBoundary(t, f.e, f.done)
	var d struct {
		Job    struct{ Worker string } `json:"job"`
		Worker string                  `json:"worker"`
		Steps  []struct {
			Name       string `json:"name"`
			DurationMs *int64 `json:"durationMs"`
		} `json:"steps"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", f.done)), &d)
		if len(d.Steps) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(d.Steps) != 1 || d.Steps[0].DurationMs == nil || *d.Steps[0].DurationMs != 2000 {
		t.Fatalf("steps = %+v; want one step of 2000 ms", d.Steps)
	}
	if d.Worker != "This computer" || d.Job.Worker != "This computer" {
		t.Errorf("worker = %q (job %q); want the worker's name, This computer", d.Worker, d.Job.Worker)
	}
}

// A retried job's steps come from its latest attempt only: attempt 1 failed in step 1, attempt 2 ran it again, and
// step 1 shows attempt 2's duration, not the time across the retry.
func TestJobDetailStepsAreTheLatestAttemptOnly(t *testing.T) {
	f := newJobsFixture(t)
	bus := f.e.bus
	emit := func(e events.Event) {
		t.Helper()
		if err := bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindStepStart, Level: events.LevelInfo, StepIndex: 1, StepName: "Video"})
	f.e.clock.Advance(1 * time.Second)
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindStepEnd, Level: events.LevelError, StepIndex: 1, StepName: "Video"})
	f.e.clock.Advance(10 * time.Second)

	// Retry the failed job and claim it again: the second claim is attempt 2.
	ctx := context.Background()
	if err := f.q.Retry(ctx, f.failed, 0); err != nil {
		t.Fatalf("retry: %v", err)
	}
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.failed || j.Attempt != 2 {
		t.Fatalf("claim after retry = %+v, %v; want the failed job as attempt 2", j, err)
	}
	setRunStartedAt(t, f.e, j.ID, stepTimesRecordedFrom.Add(time.Hour))
	emit(events.Event{JobID: f.failed, Attempt: 2, Kind: events.KindStepStart, Level: events.LevelInfo, StepIndex: 1, StepName: "Video"})
	f.e.clock.Advance(2 * time.Second)
	// The end is written when the run finishes; it carries the step's own two seconds, and the clock has moved
	// on since, so neither attempt's end time is the step's duration.
	f.e.clock.Advance(5 * time.Second)
	emit(events.Event{JobID: f.failed, Attempt: 2, Kind: events.KindStepEnd, Level: events.LevelInfo, StepIndex: 1, StepName: "Video", DurationMS: 2000})

	shiftEventsAfterBoundary(t, f.e, f.failed)
	var d struct {
		Steps []struct {
			DurationMs *int64 `json:"durationMs"`
		} `json:"steps"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", f.failed)), &d)
		if len(d.Steps) == 1 && d.Steps[0].DurationMs != nil && *d.Steps[0].DurationMs == 2000 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(d.Steps) != 1 || d.Steps[0].DurationMs == nil || *d.Steps[0].DurationMs != 2000 {
		t.Fatalf("steps = %+v; want one step of attempt 2's 2000 ms only", d.Steps)
	}
}
