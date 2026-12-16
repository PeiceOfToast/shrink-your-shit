// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The version gate on the worker's side (remote workers PR 5, L-REM-2): the server answers 426 update_worker
// with its sentence, and the worker stops rather than asking again. The message is the server's own, so a call
// from a paired worker says "Update this worker to <version>." once and the person sees it.

// updateGate answers every call with the version gate's 426.
func updateGate(t *testing.T, message string, calls *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The build download is the worker's own next step after a refusal (PR4), not another ask; it is not counted.
		if r.URL.Path != "/api/worker/v2/binary" {
			atomic.AddInt32(calls, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		io.WriteString(w, `{"error":{"code":"update_worker","message":"`+message+`"}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAWorkerAtTheVersionGateStopsSayingHelloOnce: a hello refused by the gate is the worker's own answer,
// carrying the server's sentence with the version, not a refusal that is retried on the next beat.
func TestAWorkerAtTheVersionGateStopsSayingHelloOnce(t *testing.T) {
	var hellos int32
	srv := updateGate(t, "Update this worker to 1.2.3.", &hellos)
	c := &Client{Address: srv.URL, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard}

	type answer struct{ err error }
	done := make(chan answer, 1)
	go func() { done <- answer{c.heartbeat(context.Background(), srv.URL, "token")} }()
	var err error
	select {
	case a := <-done:
		err = a.err
	case <-time.After(5 * time.Second):
		t.Fatal("the heartbeat kept retrying after the version gate refused it")
	}
	var update *ErrUpdateRequired
	if !errors.As(err, &update) {
		t.Fatalf("a gate refusal = %v; want ErrUpdateRequired", err)
	}
	if update.Message != "Update this worker to 1.2.3." {
		t.Fatalf("the worker's message = %q; want the server's sentence with the version", update.Message)
	}
	if n := atomic.LoadInt32(&hellos); n != 1 {
		t.Fatalf("%d hellos; a worker told to update must not ask again", n)
	}
}

// TestAWorkerAtTheVersionGateStopsClaiming: a claim refused by the gate ends the claim loop at once, so a
// mismatched build does not keep asking for work it cannot run.
func TestAWorkerAtTheVersionGateStopsClaiming(t *testing.T) {
	// The loop checks for its tools and asks the work folder for room before it claims. Give both here: on a machine
	// without ffmpeg, or with a nearly full disk, the loop stays in its holding branch and never reaches the gate,
	// which would fail this test for the wrong reason. The tool and room refusals have their own tests
	// (TestAMachineWithoutTheToolsTakesNoJob, TestAMachineWithNoRoomTakesNoJob).
	withTools(t)
	old := freeBytes
	t.Cleanup(func() { freeBytes = old })
	freeBytes = func(string) (uint64, error) { return DefaultMinFree, nil }

	var claims int32
	srv := updateGate(t, "Update this worker to 1.2.3.", &claims)
	c := &Client{Address: srv.URL, WorkDir: t.TempDir(), ClaimEvery: 5 * time.Millisecond, Out: io.Discard}
	c.token = "token"

	done := make(chan struct{})
	go func() {
		c.workLoop(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the claim loop kept asking after the version gate refused it")
	}
	if n := atomic.LoadInt32(&claims); n != 1 {
		t.Fatalf("%d claims; a worker told to update must not ask again", n)
	}
}

// TestTheWireAnswersThatAreRetried: a transfer's 408 and 429 are the server saying try later, and a 409 is the
// wire's own race; none of them is permanent. Every other 4xx is the server's answer for good.
func TestTheWireAnswersThatAreRetried(t *testing.T) {
	for _, status := range []int{http.StatusRequestTimeout, http.StatusConflict, http.StatusTooManyRequests} {
		if (&transferError{Status: status}).permanent() {
			t.Errorf("a %d transfer answer is treated as permanent; it is retried", status)
		}
	}
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound} {
		if !(&transferError{Status: status}).permanent() {
			t.Errorf("a %d transfer answer is retried; the server will answer it the same way", status)
		}
	}
	if (&transferError{Status: http.StatusBadRequest, Code: "too_large"}).permanent() {
		t.Error("a part past its room is treated as permanent; it has its own answer")
	}
}

// A heartbeat the version gate refuses with 426 takes the server's build from the build route and re-execs: the
// refusal is not final when the update works. (The gate path in heartbeat; the update itself is tested by
// TestAGatedWorkerTakesTheBuildFromTheHeader.)
func TestAHeartbeatRefusedForAnUpdateTakesTheBuildAndRestarts(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/worker/v2/binary" {
			w.Header().Set("X-SYP-Sha256", sha(body))
			w.Header().Set("X-SYP-Version", "B")
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		io.WriteString(w, `{"error":{"code":"update_worker","message":"Update this worker to B."}}`)
	}))
	t.Cleanup(srv.Close)
	c := &Client{Address: srv.URL, Version: "A", HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.heartbeat(context.Background(), srv.URL, "tok"); !errors.Is(err, errRestarted) {
		t.Fatalf("heartbeat = %v; want the restart after the build was taken", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(body) {
		t.Errorf("the executable = %q; want the server's build", got)
	}
	if len(*restarts) != 1 {
		t.Errorf("restart calls = %v; want one", *restarts)
	}
}

// A gated worker whose server has no build for its arch says the server's sentence, and the refusal stands: the worker
// stops for good rather than retrying.
func TestAGatedWorkerWithNoBuildForItsArchSaysWhy(t *testing.T) {
	skipOffLinux(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/worker/v2/binary" {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"code":"no_build","message":"Shrink Your Shit runs on 64-bit x86 (amd64) only; this worker is linux/arm64."}}`)
			return
		}
		w.WriteHeader(http.StatusUpgradeRequired)
		io.WriteString(w, `{"error":{"code":"update_worker","message":"Update this worker to B."}}`)
	}))
	t.Cleanup(srv.Close)
	var out bytes.Buffer
	c := &Client{Address: srv.URL, Version: "A", HeartbeatEvery: 5 * time.Millisecond, Out: &out}
	exe, restarts := oldBuild(t, c)
	err := c.heartbeat(context.Background(), srv.URL, "tok")
	var update *ErrUpdateRequired
	if !errors.As(err, &update) || !StopsForGood(err) {
		t.Fatalf("heartbeat = %v; want the version refusal kept as the final stop", err)
	}
	if !strings.Contains(out.String(), "update: Shrink Your Shit runs on 64-bit x86 (amd64) only; this worker is linux/arm64.\n") {
		t.Errorf("output = %q; want the server's sentence about the missing build", out.String())
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("the executable = %q, restarts %v; want the old build kept and no restart", got, *restarts)
	}
}

// The job lock through runOne itself: a gate-driven update does not swap or re-exec while a job is running, and
// runs once that job has returned.
func TestAGateUpdateWaitsForTheJobRunningThroughRunOne(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	srv := buildServer(t, body, sha(body), "B", nil, nil)
	started, release := make(chan struct{}), make(chan struct{})
	c := &Client{Version: "A", Out: io.Discard, RenewEvery: time.Hour}
	c.Runner = func(context.Context, ClaimedJob, func(Event)) Result {
		close(started)
		<-release
		return Result{}
	}
	_, restarts := oldBuild(t, c)
	ran := make(chan struct{})
	go func() {
		c.runOne(context.Background(), ClaimedJob{})
		close(ran)
	}()
	<-started
	done := make(chan error, 1)
	go func() { done <- c.updateFromGate(context.Background(), srv.URL, "tok") }()
	time.Sleep(200 * time.Millisecond)
	if len(*restarts) != 0 {
		t.Fatalf("restart calls while the job runs = %v; want none", *restarts)
	}
	close(release)
	<-ran
	if err := <-done; err != nil {
		t.Fatalf("updateFromGate = %v; want the update once the job has returned", err)
	}
	if len(*restarts) != 1 {
		t.Errorf("restart calls after the job = %v; want one", *restarts)
	}
}

// A stop while a refused worker waits for its running job is a clean exit: the heartbeat returns nil, not the refusal,
// so the unit ends without a failure, and nothing is swapped or re-exec'd.
func TestAStopWhileTheRefusalWaitsForAJobEndsCleanly(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	var served int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/worker/v2/binary" {
			atomic.AddInt64(&served, 1)
			w.Header().Set("X-SYP-Sha256", sha(body))
			w.Header().Set("X-SYP-Version", "B")
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUpgradeRequired)
		io.WriteString(w, `{"error":{"code":"update_worker","message":"Update this worker to B."}}`)
	}))
	t.Cleanup(srv.Close)
	c := &Client{Address: srv.URL, Version: "A", HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	c.jobSlot() <- struct{}{} // a job is running
	defer func() { <-c.jobSlot() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.heartbeat(ctx, srv.URL, "tok") }()
	for deadline := time.Now().Add(5 * time.Second); atomic.LoadInt64(&served) == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("heartbeat = %v; want a clean stop (nil)", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat kept running after the stop")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("executable %q, restarts %v; want the old build and no restart", got, *restarts)
	}
}
