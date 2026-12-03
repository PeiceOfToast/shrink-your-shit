// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// sayHello is the worker's heartbeat, and the folder tests this machine hands it.
func sayHello(t *testing.T, e *env, token string) helloWireJSON {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	var h helloWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	return h
}

// startPathTest is the page's Test for one library.
func startPathTest(e *env, cookie *http.Cookie, workerID string, libraryID int64) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/v2/workers/"+workerID+"/paths/test",
		mustJSON(e.t, map[string]string{"libraryId": strconv.FormatInt(libraryID, 10)}),
		write(withSession(cookie)), false)
}

// reportPathTest is the worker's answer to a test, as its client sends it.
func reportPathTest(e *env, token, id string, ok bool, message string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/worker/v2/path-test",
		mustJSON(e.t, map[string]any{"id": id, "ok": ok, "message": message}), workerAuth(token), false)
}

// workerDetailOf reads a worker's page.
func workerDetailOf(t *testing.T, e *env, cookie *http.Cookie, id string) workerDetailJSON {
	t.Helper()
	var d workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/"+id, &d)
	return d
}

// libraryTest is one library's folder test in a detail. A library the detail doesn't carry reads as
// missing, so a wrong id fails on the state rather than passing silently.
func libraryTest(d workerDetailJSON, libraryID int64) workerPathTestJSON {
	for _, l := range d.Libraries {
		if l.LibraryID == strconv.FormatInt(libraryID, 10) {
			return l.Test
		}
	}
	return workerPathTestJSON{State: "missing"}
}

// probeFiles are the markers a test left in a folder.
func probeFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), remote.ProbePrefix) {
			out = append(out, en.Name())
		}
	}
	return out
}

// nextPathTestEvent is the folder test's end on the stream.
func nextPathTestEvent(t *testing.T, ch <-chan events.Event) events.Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no worker.path_test event")
		return events.Event{}
	}
}

// waitForTestState reads the detail until one library's test reaches state, or the wait runs out.
func waitForTestState(t *testing.T, e *env, cookie *http.Cookie, workerID string, libraryID int64, state string) workerDetailJSON {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		d := workerDetailOf(t, e, cookie, workerID)
		if got := libraryTest(d, libraryID); got.State == state {
			return d
		} else if time.Now().After(deadline) {
			t.Fatalf("library %d never reached %q; its test = %+v", libraryID, state, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A folder test's whole way round: the page starts it, the worker's hello carries it out, and the
// worker's answer ends it with the worker's own sentence on a failure. The files both sides leave
// are removed, and each end reaches the stream as worker.path_test.
func TestFolderTestRoundTrip(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read_write"),
	}}))
	ended, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()

	rec := startPathTest(e, cookie, a.WorkerID, movies.ID)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"pending"`) {
		t.Fatalf("start a test = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "pending" || got.At == nil {
		t.Fatalf("a started test = %+v; want pending with its time", got)
	}

	// The worker hears about it on its hello, and this machine's marker is in the folder.
	hello := sayHello(t, e, a.Token)
	if len(hello.PathTests) != 1 {
		t.Fatalf("hello's folder tests = %+v; want one", hello.PathTests)
	}
	pt := hello.PathTests[0]
	if pt.ID == "" || pt.Path != movies.Path || pt.ServerPath != movies.Path || !pt.Write {
		t.Fatalf("the test on the wire = %+v", pt)
	}
	marker := filepath.Join(movies.Path, remote.ProbeName(pt.ID))
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("this machine's marker = %v", err)
	}

	// read_write: the worker leaves its own file, and the server finds it in its own view.
	if err := os.WriteFile(filepath.Join(movies.Path, remote.ProbeWriteName(pt.ID)), []byte("worker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := reportPathTest(e, a.Token, pt.ID, true, ""); rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "ok" || got.Message != "" || got.At == nil {
		t.Errorf("a passed test = %+v; want ok", got)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("markers after the test = %v; want none", files)
	}
	if ev := nextPathTestEvent(t, ended); ev.Kind != events.KindWorkerPathTest || ev.WorkerID != a.WorkerID ||
		ev.LibraryID != id || ev.Message != "" {
		t.Errorf("the pass's event = %+v", ev)
	}

	// A worker that cannot see the folder says so in its own sentence, and that is the failure.
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start again = %d %s", rec.Code, rec.Body)
	}
	hello = sayHello(t, e, a.Token)
	pt = hello.PathTests[0]
	if rec := reportPathTest(e, a.Token, pt.ID, false, "This worker can't open /mnt/movies."); rec.Code != http.StatusOK {
		t.Fatalf("report a failure = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "failed" ||
		got.Message != "This worker can't open /mnt/movies." {
		t.Errorf("a worker's failure = %+v", got)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("markers after a failed test = %v; want none", files)
	}
	if ev := nextPathTestEvent(t, ended); ev.Message != "Worker-001 can't open /mnt/movies." || ev.LibraryID != id {
		t.Errorf("the failure's event = %+v", ev)
	}

	// read_write where the worker's own file never appeared in this machine's view: the mapping
	// points at another folder, and the test fails with the sentence that says so.
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start a third time = %d %s", rec.Code, rec.Body)
	}
	hello = sayHello(t, e, a.Token)
	pt = hello.PathTests[0]
	if rec := reportPathTest(e, a.Token, pt.ID, true, ""); rec.Code != http.StatusOK {
		t.Fatalf("report without the worker's file = %d %s", rec.Code, rec.Body)
	}
	want := "The worker's test file didn't appear in " + movies.Path + ". The mapping doesn't point to the same folder."
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "failed" || got.Message != want {
		t.Errorf("a missing worker file = %+v; want %q", got, want)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("markers after the mapping failure = %v; want none", files)
	}
	if ev := nextPathTestEvent(t, ended); ev.Message != want {
		t.Errorf("the mapping failure's event = %+v", ev)
	}
}

// A report belongs to the worker it is about: another worker naming a test that is not its own is an
// unknown test, so the first worker's test stays pending and its markers stay in the folder.
func TestPathTestReportIsScopedToItsWorker(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	b := pairWorker(t, e, cookie, "Laptop")
	sayHello(t, e, a.Token)
	sayHello(t, e, b.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the first worker's library = %d %s", rec.Code, rec.Body)
	}
	ended, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()

	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	hello := sayHello(t, e, a.Token)
	if len(hello.PathTests) != 1 {
		t.Fatalf("the first worker's folder tests = %+v; want one", hello.PathTests)
	}
	probeID := hello.PathTests[0].ID
	marker := filepath.Join(movies.Path, remote.ProbeName(probeID))
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("this machine's marker = %v", err)
	}

	// The second worker reports on the first worker's test id. The test is not its own, so the
	// answer is the same as any unknown id and nothing moves.
	if rec := reportPathTest(e, b.Token, probeID, true, ""); rec.Code != http.StatusOK {
		t.Fatalf("another worker's report = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "pending" {
		t.Errorf("the first worker's test after another worker's report = %+v; want pending", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the first worker's marker was removed by another worker's report: %v", err)
	}
	if files := probeFiles(t, movies.Path); len(files) != 1 {
		t.Errorf("markers after another worker's report = %v; want the first worker's one", files)
	}
	select {
	case ev := <-ended:
		t.Errorf("another worker's report ended a test: %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

// A test of a folder this machine cannot write in ends at the worker's hello, without asking the
// worker to look for a marker that isn't there.
func TestFolderTestSaysWhenThisComputerCannotWrite(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read"),
	}}))
	ended, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	// The library's folder goes away before the worker is asked.
	if err := os.RemoveAll(movies.Path); err != nil {
		t.Fatal(err)
	}
	hello := sayHello(t, e, a.Token)
	if len(hello.PathTests) != 0 {
		t.Errorf("hello's folder tests = %+v; want none with no marker", hello.PathTests)
	}
	want := "This computer can't write " + movies.Path + "."
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "failed" || got.Message != want {
		t.Errorf("a folder this machine can't write = %+v; want %q", got, want)
	}
	if ev := nextPathTestEvent(t, ended); ev.Message != want {
		t.Errorf("the failure's event = %+v", ev)
	}
}

// An offline worker is refused before anything is started; a library it does not take, and this
// computer's own worker, get the page's "Tick the library first.".
func TestFolderTestRefusals(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	movies := addTestLibrary(t, e, "Movies")
	tv := addTestLibrary(t, e, "TV")
	id := strconv.FormatInt(movies.ID, 10)
	patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read"),
	}}))

	// The worker has not said hello, so it is offline: nothing is made waiting and no marker is made.
	rec := startPathTest(e, cookie, a.WorkerID, movies.ID)
	code, message, _ := errorBody(t, rec)
	if rec.Code != http.StatusConflict || code != "worker_offline" ||
		message != "This worker is offline, so its folder can't be checked." {
		t.Errorf("a test of an offline worker = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "untested" {
		t.Errorf("an offline test changed the state: %+v", got)
	}
	if pending, err := e.remoteStore.PendingTests(context.Background(), a.WorkerID); err != nil || len(pending) != 0 {
		t.Errorf("an offline test was made waiting: %+v, %v", pending, err)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("an offline test left markers %v", files)
	}

	sayHello(t, e, a.Token)
	refused := func(name string, workerID string, libraryID string) {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v2/workers/"+workerID+"/paths/test",
			mustJSON(t, map[string]string{"libraryId": libraryID}), write(withSession(cookie)), false)
		code, message, raw := errorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != "invalid_setting" ||
			message != "Tick the library first." || raw["field"] != "libraryId" {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	refused("a library the worker does not take", a.WorkerID, strconv.FormatInt(tv.ID, 10))
	refused("this computer's own worker", "local", id)
	refused("an id that is not a library", a.WorkerID, "nope")
	if pending, err := e.remoteStore.PendingTests(context.Background(), a.WorkerID); err != nil || len(pending) != 0 {
		t.Errorf("a refused test was made waiting: %+v, %v", pending, err)
	}
}

// A test nobody answers ends failed after its minute: with the offline half of the sentence when the
// worker has gone quiet, and without it when the worker is still saying hello.
func TestFolderTestExpires(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read"),
	}}))
	ended, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()

	// Gone quiet: the worker's last hello is a minute old when the test's minute is up.
	sayHello(t, e, a.Token)
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	if len(sayHello(t, e, a.Token).PathTests) != 1 {
		t.Fatalf("the test was never handed to the worker")
	}
	e.clock.Advance(remote.OfflineAfter + time.Second)
	want := "The worker didn't answer within 60 s; it is offline."
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "failed" || got.Message != want || got.At == nil {
		t.Errorf("an offline test's minute = %+v; want %q", got, want)
	}
	if ev := nextPathTestEvent(t, ended); ev.Message != want || ev.LibraryID != id {
		t.Errorf("the expiry's event = %+v", ev)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("an expired test left markers %v", files)
	}

	// Still saying hello: the last one is only eleven seconds old when the test's minute is up, so the
	// sentence has no offline half. A hello first brings the worker back after its quiet minute.
	sayHello(t, e, a.Token)
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start again = %d %s", rec.Code, rec.Body)
	}
	if len(sayHello(t, e, a.Token).PathTests) != 1 {
		t.Fatalf("the second test was never handed to the worker")
	}
	e.clock.Advance(50 * time.Second)
	if hello := sayHello(t, e, a.Token); len(hello.PathTests) != 1 {
		t.Fatalf("the test ended before its minute: %+v", hello.PathTests)
	}
	e.clock.Advance(11 * time.Second)
	sayHello(t, e, a.Token)
	want = "The worker didn't answer within 60 s."
	// The hello itself ends the test, so the stream hears it before the page looks again.
	if ev := nextPathTestEvent(t, ended); ev.Message != want {
		t.Errorf("the online expiry's event = %+v", ev)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "failed" || got.Message != want {
		t.Errorf("an online test's minute = %+v; want %q", got, want)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("the online expiry left markers %v", files)
	}
}

// Saving a folder that changed, or dropping it, ends its waiting test and takes its marker with it;
// saving the same mapping leaves the test alone.
func TestSavingAFolderRemovesItsWaitingMarker(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	save := func(path, mode string) {
		t.Helper()
		rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
			libraryEntry(id, path, mode),
		}}))
		if rec.Code != http.StatusOK {
			t.Fatalf("save %s %s = %d %s", path, mode, rec.Code, rec.Body)
		}
	}
	save(movies.Path, "read")
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	if len(sayHello(t, e, a.Token).PathTests) != 1 {
		t.Fatalf("the test was never handed to the worker")
	}
	if len(probeFiles(t, movies.Path)) != 1 {
		t.Fatalf("the marker was never written")
	}
	save(movies.Path, "read")
	if len(probeFiles(t, movies.Path)) != 1 {
		t.Errorf("saving the same mapping took the waiting marker")
	}
	save(movies.Path, "read_write")
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("a mode change left the old marker: %v", files)
	}
}

// The worker's own sentence reaches the page clean: control characters gone, trimmed, capped, and a
// sentence when the machine says nothing.
func TestWorkerSentenceIsClean(t *testing.T) {
	if got := workerSentence("This worker can't open /mnt/movies.\x00\x07 \n"); got != "This worker can't open /mnt/movies." {
		t.Errorf("a sentence with control characters = %q", got)
	}
	if got := workerSentence(" \x01\x02 "); got != "The worker couldn't check the folder." {
		t.Errorf("an empty sentence = %q", got)
	}
	if got := workerSentence(strings.Repeat("é", 400)); len([]rune(got)) != 300 {
		t.Errorf("a long sentence = %d runes; want 300", len([]rune(got)))
	}
}

// TestClientAnswersAFolderTest runs the real worker client against the real server: the hello takes
// the test out, the client looks in the folder the person gave, leaves its own file for a read_write
// mapping, and reports. One mapping points at the same folder and passes; one points at a different
// folder and fails in the server's own view.
func TestClientAnswersAFolderTest(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ts := httptest.NewServer(e.srv)
	defer ts.Close()

	p := createPairing(t, e, cookie)
	out := &syncBuffer{}
	c := &remote.Client{
		Address: strings.TrimPrefix(ts.URL, "http://"), Code: p.Code, Name: "Den PC", Version: "test",
		Out: out, HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	// The request waits; the person allows it, and the client's hello brings it online.
	var requestID string
	deadline := time.Now().Add(5 * time.Second)
	for requestID == "" {
		if time.Now().After(deadline) {
			t.Fatalf("the client's join never waited: %s", out)
		}
		pending, err := e.remoteStore.Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) > 0 {
			requestID = pending[0].ID
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
	row := allowRequest(t, e, cookie, requestID)
	for {
		if list := findWorker(t, e, cookie, row.ID); list != nil && list.State == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the client never came online: %s", out)
		}
		time.Sleep(5 * time.Millisecond)
	}

	movies := addTestLibrary(t, e, "Movies")
	tv := addTestLibrary(t, e, "TV")
	elsewhere := t.TempDir()
	rec := patchWorkerAs(e, cookie, row.ID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(movies.ID, 10), movies.Path, "read_write"),
		libraryEntry(strconv.FormatInt(tv.ID, 10), elsewhere, "read"),
	}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save the libraries = %d %s", rec.Code, rec.Body)
	}

	// The same folder on both sides passes, and the client's own file is found in this machine's view.
	if rec := startPathTest(e, cookie, row.ID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start the identity test = %d %s", rec.Code, rec.Body)
	}
	if got := libraryTest(waitForTestState(t, e, cookie, row.ID, movies.ID, "ok"), movies.ID); got.Message != "" {
		t.Errorf("the identity test = %+v; want a clean pass", got)
	}
	if files := probeFiles(t, movies.Path); len(files) != 0 {
		t.Errorf("the identity test left markers %v", files)
	}

	// A different folder on the worker's side never sees this machine's marker, so it fails.
	if rec := startPathTest(e, cookie, row.ID, tv.ID); rec.Code != http.StatusOK {
		t.Fatalf("start the boundary test = %d %s", rec.Code, rec.Body)
	}
	want := "The worker's test file didn't appear in " + tv.Path + ". The mapping doesn't point to the same folder."
	if got := libraryTest(waitForTestState(t, e, cookie, row.ID, tv.ID, "failed"), tv.ID); got.Message != want {
		t.Errorf("the boundary test = %+v; want %q", got, want)
	}
	if files := probeFiles(t, tv.Path); len(files) != 0 {
		t.Errorf("the boundary test left markers %v", files)
	}
	if files := probeFiles(t, elsewhere); len(files) != 0 {
		t.Errorf("the boundary test wrote in the worker's folder: %v", files)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
}

// A library whose stored folder is empty has nothing to look in. Its test ends at once, with the sentence the page shows,
// asks the worker to look nowhere, and logs no warning: testing "" would look in the working directory and log that as a
// failure of the worker.
func TestAFolderTestWithNoFolderSetEndsAtOnce(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "", "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the library with no folder = %d %s", rec.Code, rec.Body)
	}
	warned, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()

	rec := startPathTest(e, cookie, a.WorkerID, movies.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"state":"untested"`) {
		t.Errorf("start answered %s; want the test untested at once", rec.Body)
	}
	if hello := sayHello(t, e, a.Token); len(hello.PathTests) != 0 {
		t.Errorf("the worker was asked to test a folder it does not have: %+v", hello.PathTests)
	}
	got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID)
	if got.State != "untested" || !strings.Contains(got.Message, "No folder is set") {
		t.Errorf("the test = %+v; want untested with the no-folder sentence", got)
	}
	select {
	case ev := <-warned:
		t.Errorf("a folder test with no folder logged %+v; want no line", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

// The server's log line for a worker's failed answer names the worker, as the Workers page does.
func TestTheServerLogNamesTheWorkerThatCouldNotOpen(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, movies.Path, "read"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the library = %d %s", rec.Code, rec.Body)
	}
	ended, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerPathTest})
	defer stop()
	if rec := startPathTest(e, cookie, a.WorkerID, movies.ID); rec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	hello := sayHello(t, e, a.Token)
	if len(hello.PathTests) != 1 {
		t.Fatalf("the folder tests = %+v; want one", hello.PathTests)
	}
	if rec := reportPathTest(e, a.Token, hello.PathTests[0].ID, false, "This worker can't open "+movies.Path+"."); rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s", rec.Code, rec.Body)
	}
	ev := nextPathTestEvent(t, ended)
	want := "Worker-001 can't open " + movies.Path + "."
	if ev.Message != want {
		t.Errorf("the log line = %q; want %q", ev.Message, want)
	}
}

// A folder of only spaces is no folder: the save keeps it as none, so its test takes the same untested path and asks the
// worker nothing.
func TestAWhitespaceFolderIsNoFolderAndEndsUntested(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "   ", "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the library with a blank folder = %d %s", rec.Code, rec.Body)
	}
	rec := startPathTest(e, cookie, a.WorkerID, movies.ID)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"untested"`) {
		t.Errorf("start = %d %s; want untested at once", rec.Code, rec.Body)
	}
	if hello := sayHello(t, e, a.Token); len(hello.PathTests) != 0 {
		t.Errorf("the worker was asked to test a blank folder: %+v", hello.PathTests)
	}
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.State != "untested" {
		t.Errorf("the test = %+v; want untested", got)
	}
}

// The page disables Test for a folder that is empty, so the sentence has to be there from the save: a saved mapping with
// no folder reads untested with the no-folder sentence, without anyone asking the worker.
func TestSavingAMappingWithNoFolderStoresUntestedAndTheSentence(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "", "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the library with no folder = %d %s", rec.Code, rec.Body)
	}
	got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID)
	if got.State != "untested" || got.Message != remote.NoFolderMessage {
		t.Errorf("the saved mapping's test = %+v; want untested with the no-folder sentence", got)
	}
}

// An existing mapping with a folder, saved again with the folder blanked, is a changed mapping: it goes back to untested
// with the no-folder sentence, the same as a new blank entry.
func TestChangingAMappingToNoFolderStoresUntestedAndTheSentence(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	sayHello(t, e, a.Token)
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	save := func(folder string) {
		t.Helper()
		if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
			libraryEntry(id, folder, "read_write"),
		}})); rec.Code != http.StatusOK {
			t.Fatalf("save the library with folder %q = %d %s", folder, rec.Code, rec.Body)
		}
	}
	save(movies.Path)
	if got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID); got.Message != "" {
		t.Fatalf("a mapping with a folder carries a message %q before any test", got.Message)
	}
	save("")
	got := libraryTest(workerDetailOf(t, e, cookie, a.WorkerID), movies.ID)
	if got.State != "untested" || got.Message != remote.NoFolderMessage {
		t.Errorf("the changed mapping's test = %+v; want untested with the no-folder sentence", got)
	}
}
