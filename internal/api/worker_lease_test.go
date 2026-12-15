// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// The lease wire (remote workers PR 3): a paired machine claims a job under a lease, renews it, and finishes
// fenced on it; a lease that runs out puts the job back exactly once, with one warn line.

// mapForClaim saves one library for the worker, at the same folder, and marks its test passed as page 10 does
// before the worker may take a job there.
func mapForClaim(t *testing.T, e *env, cookie *http.Cookie, a joinStateWireJSON, libs ...library.Library) {
	t.Helper()
	entries := make([]map[string]string, len(libs))
	for i, l := range libs {
		entries[i] = libraryEntry(strconv.FormatInt(l.ID, 10), l.Path, "read_write")
	}
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": entries})); rec.Code != http.StatusOK {
		t.Fatalf("save the worker's libraries = %d %s", rec.Code, rec.Body)
	}
	ctx := context.Background()
	for _, l := range libs {
		p, err := e.remoteStore.StartTest(ctx, a.WorkerID, l.ID, e.clock.Now())
		if err != nil {
			t.Fatalf("start the folder test of %s: %v", l.Name, err)
		}
		if _, err := e.remoteStore.EndTest(ctx, a.WorkerID, p.ID, remote.TestOK, "", e.clock.Now()); err != nil {
			t.Fatalf("pass the folder test of %s: %v", l.Name, err)
		}
	}
}

// markTested passes the folder test of one mapping saved by an earlier PATCH.
func markTested(t *testing.T, e *env, workerID string, libID int64) {
	t.Helper()
	p, err := e.remoteStore.StartTest(context.Background(), workerID, libID, e.clock.Now())
	if err != nil {
		t.Fatalf("start the folder test: %v", err)
	}
	if _, err := e.remoteStore.EndTest(context.Background(), workerID, p.ID, remote.TestOK, "", e.clock.Now()); err != nil {
		t.Fatalf("pass the folder test: %v", err)
	}
}

// enqueueJob puts one file of a library in the queue, as a scan would, and answers the job's id and path.
func enqueueJob(t *testing.T, e *env, lib library.Library, name string) (int64, string) {
	t.Helper()
	ctx := context.Background()
	var fileID int64
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO files(library_id, rel_path, size, mtime, file_id) VALUES(?, ?, 1000, 1, ?)`,
			lib.ID, name, "fid-"+name)
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatalf("insert file %s: %v", name, err)
	}
	flows := flow.Open(e.db)
	wf, _, err := flows.CreateFromStarter(ctx, "shrink-videos", "Shrink")
	if err != nil {
		t.Fatalf("save workflow: %v", err)
	}
	path := filepath.Join(lib.Path, name)
	id, _, err := e.queue.Enqueue(ctx, fileID, lib.ID, wf, 1, path, "scan")
	if err != nil {
		t.Fatalf("enqueue %s: %v", name, err)
	}
	return id, path
}

// workerAuth is a worker call's headers: its token, and the api level every build of this wire sends. A call
// without the level is a build this server cannot take, so the gate would answer it 426 (L-REM-2).
func workerAuth(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token, "X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}
}

// claimAs is the worker's claim call.
func claimAs(t *testing.T, e *env, token string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/claim", "", workerAuth(token), false)
}

// claimed reads a claim's answer.
func claimed(t *testing.T, rec *httptest.ResponseRecorder) remote.ClaimAnswer {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("claim = %d %s", rec.Code, rec.Body)
	}
	var c remote.ClaimAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatalf("claim answer isn't the shape: %v\n%s", err, rec.Body)
	}
	return c
}

// renewAs is the worker's renew call.
func renewAs(t *testing.T, e *env, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/renew", mustJSON(t, body), workerAuth(token), false)
}

// finishAs is the worker's finish call.
func finishAs(t *testing.T, e *env, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/finish", mustJSON(t, body), workerAuth(token), false)
}

// claimBody is one claim's job as a renew or finish names it.
func claimBody(t *testing.T, c remote.ClaimAnswer) map[string]any {
	t.Helper()
	if c.Job == nil {
		t.Fatal("the claim gave no job")
	}
	return map[string]any{"id": c.Job.ID, "attempt": c.Job.Attempt, "leaseId": c.Job.LeaseID}
}

// workerRead is a workers page read, which sweeps expired leases.
func workerRead(e *env, cookie *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodGet, "/api/v2/workers", "", withSession(cookie), false)
}

// jobLease reads a job's lease columns.
func jobLease(t *testing.T, e *env, id int64) (string, *time.Time, string, int) {
	t.Helper()
	var state, workerID string
	var leaseID sql.NullString
	var until sql.NullInt64
	var tries int
	if err := e.db.Read().QueryRow(`SELECT state, COALESCE(worker_id, ''), lease_id, lease_until, tries
		FROM jobs WHERE id = ?`, id).Scan(&state, &workerID, &leaseID, &until, &tries); err != nil {
		t.Fatal(err)
	}
	var at *time.Time
	if until.Valid {
		ts := time.UnixMilli(until.Int64).UTC()
		at = &ts
	}
	return state, at, leaseID.String, tries
}

// nextLeaseEvent waits for the next event of a kind.
func nextLeaseEvent(t *testing.T, ch <-chan events.Event, kind events.Kind) events.Event {
	t.Helper()
	select {
	case ev := <-ch:
		if ev.Kind != kind {
			t.Fatalf("event = %+v; want %s", ev, kind)
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatalf("no %s event", kind)
		return events.Event{}
	}
}

// A claim hands the worker a job under a new lease, written on the row with the time it runs out; nothing else is
// ready for the same worker until it finishes or the lease lapses.
func TestClaimHoldsTheJobUnderALease(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, path := enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatalf("claim gave no job")
	}
	wantUntil := e.clock.Now().Add(remote.LeaseFor).UTC().Format(time.RFC3339)
	if c.Job.ID != strconv.FormatInt(jobID, 10) || c.Job.Attempt != 1 ||
		len(c.Job.LeaseID) != remote.LeaseIDLen || c.Job.LeaseUntil != wantUntil || c.Job.Path != path {
		t.Fatalf("the claimed job = %+v; want job %d attempt 1, a %d-hex lease until %s, path %s",
			c.Job, jobID, remote.LeaseIDLen, wantUntil, path)
	}
	if l := c.Job.Library; l.ID != strconv.FormatInt(lib.ID, 10) || l.Name != lib.Name ||
		l.ServerPath != lib.Path || l.WorkerPath != lib.Path || l.Mode != remote.ModeReadWrite {
		t.Errorf("the claimed job's library = %+v", l)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "running" || leaseID != c.Job.LeaseID || at == nil || !at.Equal(e.clock.Now().Add(remote.LeaseFor)) || tries != 0 {
		t.Errorf("the row = %s, lease %q until %v, %d tries; want running under the claim's lease", state, leaseID, at, tries)
	}
	// The one job is the worker's now: a second claim has nothing.
	if second := claimed(t, claimAs(t, e, a.Token)); second.Job != nil {
		t.Errorf("a second claim = %+v; want no job", second.Job)
	}
}

// The claim takes only the libraries the worker takes, and only where its folder test passed: an unproven mapping
// is not used (page 10), so its jobs stay waiting.
func TestClaimTakesOnlyTestedMappings(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	taken := addTestLibrary(t, e, "Taken")
	untested := addTestLibrary(t, e, "Untested")
	notMapped := addTestLibrary(t, e, "Not mapped")
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(taken.ID, 10), taken.Path, "read_write"),
		libraryEntry(strconv.FormatInt(untested.ID, 10), untested.Path, "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the worker's libraries = %d %s", rec.Code, rec.Body)
	}
	markTested(t, e, a.WorkerID, taken.ID)
	enqueueJob(t, e, untested, "u.mkv")
	enqueueJob(t, e, notMapped, "n.mkv")

	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim took %+v; want nothing: neither library is proven", c.Job)
	}
	wantID, _ := enqueueJob(t, e, taken, "t.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(wantID, 10) {
		t.Fatalf("the claim = %+v; want the job in the proven mapping %d", c.Job, wantID)
	}
}

// Every gate the person set is read on the server at the claim: the pause for all, the worker's own pause, and its
// hours. A held claim asks again and takes the job once the gate lifts.
func TestClaimHonoursPausesAndHours(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")

	if err := settings.SetFlag(ctx, e.db, worker.AllKey, true); err != nil {
		t.Fatal(err)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim while every worker is paused took %+v; want nothing", c.Job)
	}
	if err := settings.SetFlag(ctx, e.db, worker.AllKey, false); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetFlag(ctx, e.db, worker.PauseKey(a.WorkerID), true); err != nil {
		t.Fatal(err)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim while the worker is paused took %+v; want nothing", c.Job)
	}
	if err := settings.SetFlag(ctx, e.db, worker.PauseKey(a.WorkerID), false); err != nil {
		t.Fatal(err)
	}
	// The clock is 04:00 when the hours say 09:00 to 17:00.
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{
		"hours": map[string]string{"from": "09:00", "to": "17:00"},
	})); rec.Code != http.StatusOK {
		t.Fatalf("save the hours = %d %s", rec.Code, rec.Body)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim outside the worker's hours took %+v; want nothing", c.Job)
	}
	e.clock.Advance(6 * time.Hour) // 10:00
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim inside the hours = %+v; want job %d", c.Job, jobID)
	}
}

// A lease that runs out puts the job back to waiting once, with no try counted and the attempt closed requeued;
// the page read that sweeps it writes one warn line naming how many moved, and a second read writes none.
func TestExpiredLeaseGoesBackOnceWithOneWarning(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	requeued, stopRequeued := e.bus.Subscribe(events.Filter{Kind: events.KindRequeued})
	defer stopRequeued()
	warnings, stopWarnings := e.bus.Subscribe(events.Filter{Kind: events.KindWarning, Source: "workers"})
	defer stopWarnings()

	e.clock.Advance(remote.LeaseFor + time.Second)
	if rec := workerRead(e, cookie); rec.Code != http.StatusOK {
		t.Fatalf("workers = %d %s", rec.Code, rec.Body)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "waiting" || at != nil || leaseID != "" || tries != 0 {
		t.Errorf("after the sweep the job = %s, lease %q until %v, %d tries; want waiting with no lease and no try",
			state, leaseID, at, tries)
	}
	var outcome string
	var closed int
	if err := e.db.Read().QueryRow(`SELECT COALESCE(outcome, ''), CASE WHEN finished_at IS NULL THEN 0 ELSE 1 END
		FROM job_attempts WHERE job_id = ? AND attempt = ?`, jobID, c.Job.Attempt).Scan(&outcome, &closed); err != nil {
		t.Fatal(err)
	}
	if outcome != "requeued" || closed != 1 {
		t.Errorf("the attempt row = %q closed %d; want requeued and closed", outcome, closed)
	}
	if ev := nextLeaseEvent(t, requeued, events.KindRequeued); ev.JobID != jobID || ev.Reason != leaseLostWhy {
		t.Errorf("the job's History line = %+v", ev)
	}
	warn := nextLeaseEvent(t, warnings, events.KindWarning)
	if warn.Code != "worker.lease_expired" || warn.Level != events.LevelWarn ||
		warn.Message != "Worker-001: 1 file went back to the queue: its worker stopped answering." || warn.JobID != 0 {
		t.Errorf("the warn line = %+v", warn)
	}

	// The second read finds nothing to move and writes nothing.
	if rec := workerRead(e, cookie); rec.Code != http.StatusOK {
		t.Fatalf("the second workers read = %d %s", rec.Code, rec.Body)
	}
	select {
	case ev := <-requeued:
		t.Fatalf("a second sweep wrote %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case ev := <-warnings:
		t.Fatalf("a second sweep warned %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
	// The job is claimable again, as a new attempt.
	next := claimed(t, claimAs(t, e, a.Token))
	if next.Job == nil || next.Job.ID != strconv.FormatInt(jobID, 10) || next.Job.Attempt != 2 {
		t.Fatalf("the claim after the sweep = %+v; want job %d attempt 2", next.Job, jobID)
	}
}

// A renew or a finish that arrives after the lease ran out is refused with lease_gone, and the job is the queue's
// again: the late report is never written and the job stays claimable.
func TestLateRenewAndFinishGetLeaseGone(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))

	e.clock.Advance(remote.LeaseFor + time.Second)
	body := claimBody(t, c)
	if rec := renewAs(t, e, a.Token, body); rec.Code != http.StatusConflict || !jsonHas(rec, `"code":"lease_gone"`) {
		t.Fatalf("the late renew = %d %s; want 409 lease_gone", rec.Code, rec.Body)
	}
	body["result"] = map[string]any{"verdict": "done", "outcome": "smaller"}
	rec := finishAs(t, e, a.Token, body)
	if rec.Code != http.StatusConflict || !jsonHas(rec, `"code":"lease_gone"`) {
		t.Fatalf("the late finish = %d %s; want 409 lease_gone", rec.Code, rec.Body)
	}
	if want := "This job isn't yours any more. It went back to the queue, and another worker may have taken it."; !jsonHas(rec, want) {
		t.Errorf("the finish's sentence = %s; want %q", rec.Body, want)
	}
	if state, _, _, _ := jobLease(t, e, jobID); state != "waiting" {
		t.Errorf("the job after the late calls = %s; want waiting", state)
	}

	// Nothing deadlocks: the next claim takes it, the old finish is still refused, and the new one lands.
	next := claimed(t, claimAs(t, e, a.Token))
	if next.Job == nil || next.Job.Attempt != c.Job.Attempt+1 {
		t.Fatalf("the claim after lease_gone = %+v; want attempt %d", next.Job, c.Job.Attempt+1)
	}
	if rec := finishAs(t, e, a.Token, body); rec.Code != http.StatusConflict {
		t.Fatalf("the old finish after the new claim = %d %s; want 409", rec.Code, rec.Body)
	}
	fresh := claimBody(t, next)
	fresh["result"] = map[string]any{"verdict": "done", "outcome": "smaller"}
	if rec := finishAs(t, e, a.Token, fresh); rec.Code != http.StatusOK {
		t.Fatalf("the new lease's finish = %d %s", rec.Code, rec.Body)
	}
	if state, _, _, _ := jobLease(t, e, jobID); state != "done" {
		t.Errorf("the job after the new finish = %s; want done", state)
	}
}

// jsonHas reports whether the body carries s, for a pinned sentence or code.
func jsonHas(rec *httptest.ResponseRecorder, s string) bool {
	return bytes.Contains(rec.Body.Bytes(), []byte(s))
}

// A renew extends the lease and puts the worker's events in the job's log; the progress it carries is accepted and
// not read yet. The job survives a sweep inside the renewed lease and goes back after it.
func TestRenewExtendsTheLeaseAndStoresEvents(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	notes, stop := e.bus.Subscribe(events.Filter{JobID: jobID, Kind: events.KindNote})
	defer stop()

	e.clock.Advance(30 * time.Second)
	body := claimBody(t, c)
	body["events"] = []map[string]string{{"level": "warn", "code": "encode.slow", "message": "the encoder is slower than usual"}}
	body["progress"] = map[string]any{"percent": 42, "step": "encode"}
	rec := renewAs(t, e, a.Token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body)
	}
	wantUntil := e.clock.Now().Add(remote.LeaseFor).UTC().Format(time.RFC3339)
	if !jsonHas(rec, `"leaseUntil":"`+wantUntil+`"`) {
		t.Errorf("the renew answer = %s; want leaseUntil %s", rec.Body, wantUntil)
	}
	if _, at, _, _ := jobLease(t, e, jobID); at == nil || !at.Equal(e.clock.Now().Add(remote.LeaseFor)) {
		t.Errorf("the renewed lease ends %v; want %v", at, e.clock.Now().Add(remote.LeaseFor))
	}
	ev := nextLeaseEvent(t, notes, events.KindNote)
	if ev.Level != events.LevelWarn || ev.Code != "encode.slow" || ev.Source != "worker" ||
		ev.Message != "the encoder is slower than usual" || ev.Attempt != c.Job.Attempt {
		t.Errorf("the worker's line = %+v", ev)
	}
	// Inside the renewed lease the job stays running; past it the sweep moves it.
	e.clock.Advance(59 * time.Second)
	workerRead(e, cookie)
	if state, _, _, _ := jobLease(t, e, jobID); state != "running" {
		t.Fatalf("the job 89 s after the claim = %s; want running under the renewed lease", state)
	}
	e.clock.Advance(2 * time.Second)
	workerRead(e, cookie)
	if state, _, _, _ := jobLease(t, e, jobID); state != "waiting" {
		t.Fatalf("the job past the renewed lease = %s; want waiting", state)
	}
}

// A finish writes the result the worker sent and clears the lease; a result the queue cannot take is refused as a
// bad request and leaves the job with its lease, so the worker can correct it.
func TestFinishWritesTheResult(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim = %+v; want job %d", c.Job, jobID)
	}

	body := claimBody(t, c)
	body["result"] = map[string]any{"verdict": "done", "outcome": "smaller", "sizeBefore": 1000, "sizeAfter": 400,
		"outputPath": filepath.Join(lib.Path, "one-shrunk.mkv")}
	body["events"] = []map[string]string{{"level": "info", "message": "converted and checked"}}
	if rec := finishAs(t, e, a.Token, body); rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	state, at, leaseID, _ := jobLease(t, e, jobID)
	if state != "done" || at != nil || leaseID != "" {
		t.Errorf("the finished job = %s, lease %q until %v; want done with no lease", state, leaseID, at)
	}
	var outcome string
	var after int64
	if err := e.db.Read().QueryRow(`SELECT COALESCE(outcome, ''), COALESCE(size_after, 0)
		FROM job_attempts WHERE job_id = ? AND attempt = ?`, jobID, c.Job.Attempt).Scan(&outcome, &after); err != nil {
		t.Fatal(err)
	}
	if outcome != "smaller" || after != 400 {
		t.Errorf("the attempt row = %q, %d after; want smaller, 400", outcome, after)
	}

	// A result the queue cannot take is refused, and the job keeps its lease for the corrected call.
	secondID, _ := enqueueJob(t, e, lib, "two.mkv")
	next := claimed(t, claimAs(t, e, a.Token))
	if next.Job == nil || next.Job.ID != strconv.FormatInt(secondID, 10) {
		t.Fatalf("the claim for the second job = %+v", next.Job)
	}
	body = claimBody(t, next)
	body["result"] = map[string]any{"verdict": "done"}
	if rec := finishAs(t, e, a.Token, body); rec.Code != http.StatusBadRequest || !jsonHas(rec, `"code":"invalid_request"`) {
		t.Fatalf("an invalid result = %d %s; want 400 invalid_request", rec.Code, rec.Body)
	}
	if state, _, leaseID, _ := jobLease(t, e, secondID); state != "running" || leaseID != next.Job.LeaseID {
		t.Errorf("the job after the invalid result = %s, lease %q; want running under its lease", state, leaseID)
	}
	body["result"] = map[string]any{"verdict": "fail", "reason": "the encoder stopped", "code": "encode.failed"}
	if rec := finishAs(t, e, a.Token, body); rec.Code != http.StatusOK {
		t.Fatalf("the corrected finish = %d %s", rec.Code, rec.Body)
	}
	if state, _, _, _ := jobLease(t, e, secondID); state != "failed" {
		t.Errorf("the failed job = %s; want failed", state)
	}
}

// TestAJobTheCapEndsIsLoggedAsStopped: a job that loses its lease jobs.LeaseLostCap times in a row is not put back, so
// its sweep line says it was stopped and why, not that it went back to the queue. The first losses still say so.
func TestAJobTheCapEndsIsLoggedAsStopped(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	warnings, stopWarnings := e.bus.Subscribe(events.Filter{Kind: events.KindWarning, Source: "workers"})
	defer stopWarnings()

	for n := 1; n <= jobs.LeaseLostCap; n++ {
		if c := claimed(t, claimAs(t, e, a.Token)); c.Job == nil {
			t.Fatalf("claim %d found no job", n)
		}
		e.clock.Advance(remote.LeaseFor + time.Second)
		if rec := workerRead(e, cookie); rec.Code != http.StatusOK {
			t.Fatalf("workers read %d = %d %s", n, rec.Code, rec.Body)
		}
		want, code := a.Name+": 1 file went back to the queue: its worker stopped answering.", "worker.lease_expired"
		if n == jobs.LeaseLostCap {
			want, code = a.Name+": 1 file was stopped: it lost contact with its worker 3 times in a row.", "worker.lease_stopped"
		}
		warn := nextLeaseEvent(t, warnings, events.KindWarning)
		if warn.Code != code || warn.Message != want || warn.Level != events.LevelWarn {
			t.Fatalf("sweep %d warned %q code %q; want %q code %q", n, warn.Message, warn.Code, want, code)
		}
	}
}

// Removing a worker that holds a job puts the job back in the same request, as an expired lease would: the attempt
// closes requeued, no try is counted, the lease is cleared, and the token is refused as removed from then on.
func TestRemovingAWorkerRequeuesItsJobsAndRefusesItsToken(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	_, _, _, triesBefore := jobLease(t, e, jobID)
	requeued, stopRequeued := e.bus.Subscribe(events.Filter{Kind: events.KindRequeued})
	defer stopRequeued()
	workers, stopWorkers := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerChanged})
	defer stopWorkers()

	rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s; want 204", rec.Code, rec.Body)
	}
	state, at, leaseID, triesAfter := jobLease(t, e, jobID)
	if state != "waiting" || at != nil || leaseID != "" || triesAfter != triesBefore {
		t.Errorf("after the remove the job = %s, lease %q until %v, %d tries; want waiting with no lease and %d tries",
			state, leaseID, at, triesAfter, triesBefore)
	}
	var outcome string
	var closed int
	if err := e.db.Read().QueryRow(`SELECT COALESCE(outcome, ''), CASE WHEN finished_at IS NULL THEN 0 ELSE 1 END
		FROM job_attempts WHERE job_id = ? AND attempt = ?`, jobID, c.Job.Attempt).Scan(&outcome, &closed); err != nil {
		t.Fatal(err)
	}
	if outcome != "requeued" || closed != 1 {
		t.Errorf("the attempt row = %q closed %d; want requeued and closed", outcome, closed)
	}
	if ev := nextLeaseEvent(t, requeued, events.KindRequeued); ev.JobID != jobID {
		t.Errorf("the requeue event = %+v; want job %d", ev, jobID)
	}
	nextLeaseEvent(t, workers, events.KindWorkerChanged)

	rec = claimAs(t, e, a.Token)
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("claim after remove: %v in %s", err, rec.Body)
	}
	if rec.Code != http.StatusUnauthorized || body.Error.Code != "worker_removed" ||
		body.Error.Message != "This worker was removed by the server." {
		t.Errorf("claim after remove = %d %+v; want 401 worker_removed", rec.Code, body.Error)
	}
	// A token the server never issued keeps the old refusal.
	if rec := claimAs(t, e, "never-issued"); rec.Code != http.StatusUnauthorized || !jsonHas(rec, `"worker_token"`) {
		t.Errorf("claim with an unknown token = %d %s; want 401 worker_token", rec.Code, rec.Body)
	}
}
