// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// detailWorker is one worker's detail as the page reads it.
func detailWorker(t *testing.T, e *env, cookie *http.Cookie, id string) workerJSON {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/workers/"+id, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker %s = %d %s", id, rec.Code, rec.Body)
	}
	var row workerDetailJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	return row.workerJSON
}

// helloCanTest is a current build's hello: it says the machine understands the test ask.
func helloCanTest(t *testing.T, e *env, token string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/hello", mustJSON(t, map[string]any{"canTest": true}), workerAuth(token), false)
}

// probeAs is the paired machine's test result post.
func probeAs(t *testing.T, e *env, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/probe", mustJSON(t, body), workerAuth(token), false)
}

// waitEvents waits until the bus's database sink has written n events matching f. The sink batches, so the wait is
// on its condition, not on a sleep sized to it.
func waitEvents(t *testing.T, e *env, f events.Filter, n int) []events.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		evs, _, err := e.bus.Query(t.Context(), f, events.Page{Limit: 20, Newest: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) >= n {
			return evs
		}
		if time.Now().After(deadline) {
			t.Fatalf("events matching %+v = %d, want %d", f, len(evs), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startEncoderTest(t *testing.T, e *env, cookie *http.Cookie, workerID string) string {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v2/workers/"+workerID+"/capabilities/test", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("test = %d %s", rec.Code, rec.Body)
	}
	var started workerTestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if started.RunID == "" {
		t.Fatal("the test answered no run id")
	}
	return started.RunID
}

// A paired machine runs the encoder test the page starts: the run is offered in its hello's answer, its verdicts
// come back as this worker's probe events and as successes in its pauses, and its end finishes the run and updates
// the families the page lists.
func TestAPairedMachineRunsTheEncoderTestThePageStarts(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	if rec := helloCanTest(t, e, a.Token); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	runID := startEncoderTest(t, e, cookie, a.WorkerID)

	// A second click joins the run rather than starting another pass.
	if again := startEncoderTest(t, e, cookie, a.WorkerID); again != runID {
		t.Fatalf("a second click started run %q; want the one going (%q)", again, runID)
	}
	// The row the page polls says the run is going.
	if row := detailWorker(t, e, cookie, a.WorkerID); row.Test == nil || !row.Test.Running || row.Test.RunID != runID {
		t.Fatalf("the worker's test = %+v; want run %q going", row.Test, runID)
	}
	// The hello's answer asks the machine to run it.
	rec := helloCanTest(t, e, a.Token)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	var answer helloWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Test == nil || answer.Test.RunID != runID {
		t.Fatalf("the hello's test ask = %+v; want run %q", answer.Test, runID)
	}

	// Two job failures are on the record; the test's success is the strongest answer and clears the count.
	pauses := hw.NewPauses(e.db, e.clock.Now, e.bus)
	for i := 0; i < 2; i++ {
		if _, err := pauses.Record(t.Context(), a.WorkerID, encode.FamilyQSV, false); err != nil {
			t.Fatal(err)
		}
	}
	if rec := probeAs(t, e, a.Token, map[string]any{
		"runId": runID, "encoder": "hevc_qsv", "family": "qsv", "available": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("probe = %d %s", rec.Code, rec.Body)
	}
	probes := waitEvents(t, e, events.Filter{Worker: a.WorkerID, Kind: events.KindProbe}, 1)
	if probes[0].Message != "hevc_qsv: passed its test" {
		t.Fatalf("probe events = %+v; want the passed sentence as this worker's", probes)
	}
	var fails int
	if err := e.db.Read().QueryRowContext(t.Context(),
		`SELECT fails FROM encoder_state WHERE worker = ? AND family = ?`, a.WorkerID, "qsv").Scan(&fails); err != nil {
		t.Fatalf("encoder_state read = %v", err)
	}
	if fails != 0 {
		t.Fatalf("the family's failures = %d; want the test's success to reset them", fails)
	}

	// The end carries the families the pass found; the run is finished and the page lists them.
	reports := []hw.FamilyReport{{Family: "qsv", Label: "Intel Quick Sync", Status: hw.FamilyOK,
		Device: "Intel UHD Graphics", Codecs: []hw.CodecReport{{Name: "hevc_qsv", OK: true}}}}
	if rec := probeAs(t, e, a.Token, map[string]any{
		"runId": runID, "done": true, "encoders": reports,
	}); rec.Code != http.StatusOK {
		t.Fatalf("done = %d %s", rec.Code, rec.Body)
	}
	row := detailWorker(t, e, cookie, a.WorkerID)
	if row.Test == nil || row.Test.Running || row.Test.FinishedAt == nil {
		t.Fatalf("the worker's test = %+v; want run %q finished", row.Test, runID)
	}
	listed := false
	for _, fam := range row.Encoders {
		if fam.Family == "qsv" {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("the worker's encoders = %+v; want the tested qsv family", row.Encoders)
	}
	waitEvents(t, e, events.Filter{Worker: a.WorkerID, Kind: events.KindWorkerEncoders}, 1)
	waitEvents(t, e, events.Filter{Worker: a.WorkerID, Kind: events.KindProbe}, 1)

	// A verdict that arrives after the run ended changes nothing. Stopping the bus flushes the sink, so this reads
	// what the late post actually queued rather than racing the 250 ms batch with a sleep.
	if rec := probeAs(t, e, a.Token, map[string]any{
		"runId": runID, "encoder": "hevc_nvenc", "family": "nvenc", "available": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("late probe = %d %s", rec.Code, rec.Body)
	}
	if err := e.bus.Close(t.Context()); err != nil {
		t.Fatalf("flush the events sink: %v", err)
	}
	late, _, err := e.bus.Query(t.Context(), events.Filter{Worker: a.WorkerID, Kind: events.KindProbe}, events.Page{Limit: 10, Newest: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(late) != 1 {
		t.Fatalf("probe events after the run ended = %+v; want the one from the run", late)
	}
}

// A machine whose build cannot test is told to update rather than handed a run it cannot run, and the refusal is
// pinned as a contract golden: the page shows the sentence.
func TestAMachineThatCannotTestIsToldToUpdate(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	// An older build heartbeats as ever, taking jobs; its hello says nothing about testing.
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(a.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/capabilities/test", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("test on a machine that cannot test = %d %s", rec.Code, rec.Body)
	}
	code, message, _ := errorBody(t, rec)
	if code != "update_worker" || message != "Update this worker to test-version." {
		t.Fatalf("refusal = %q %q; want #1030's update sentence", code, message)
	}
	if row := detailWorker(t, e, cookie, a.WorkerID); row.Test != nil {
		t.Fatalf("the refused test left run state %+v; want none", row.Test)
	}
	writeGolden(t, "worker-test-outdated", "ErrorReply", http.MethodPost,
		"/api/v2/workers/{id}/capabilities/test", rec, a.WorkerID)
}

// A test whose machine goes away ends on the row's own read, so the page's wait finishes instead of hanging.
func TestATestEndsWhenItsMachineGoesOffline(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	if rec := helloCanTest(t, e, a.Token); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	runID := startEncoderTest(t, e, cookie, a.WorkerID)
	e.clock.Advance(remote.OfflineAfter + time.Second)
	row := detailWorker(t, e, cookie, a.WorkerID)
	if row.State != "offline" {
		t.Fatalf("the worker's state = %q; want offline", row.State)
	}
	if row.Test == nil || row.Test.Running || row.Test.RunID != runID || row.Test.FinishedAt == nil {
		t.Fatalf("the worker's test = %+v; want run %q ended by the machine going away", row.Test, runID)
	}
}
