// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A build download is not cut by a total time limit: a slow link that keeps moving finishes, even when the client
// that was handed in has a short timeout.
func TestASlowBuildDownloadCompletes(t *testing.T) {
	skipOffLinux(t)
	// The bytes come 50 ms apart and the idle limit is 150 ms, while the whole download takes about 600 ms: it finishes
	// only if each byte pushes the idle timer back.
	defer func(old time.Duration) { buildIdle = old }(buildIdle)
	buildIdle = 150 * time.Millisecond
	const chunks, size = 12, 300
	body := []byte(strings.Repeat("B", chunks*size))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Header().Set("X-SYP-Sha256", sha(body))
		w.Header().Set("X-SYP-Version", "B")
		fl := w.(http.Flusher)
		for i := 0; i < chunks; i++ {
			_, _ = w.Write(body[i*size : (i+1)*size])
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	c := &Client{Version: "A", Out: io.Discard, HTTP: &http.Client{Timeout: 500 * time.Millisecond}}
	exe, restarts := oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err != nil {
		t.Fatalf("updateFromGate = %v; want the slow download to finish", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(body) || len(*restarts) != 1 {
		t.Errorf("executable %d bytes, restarts %v; want the whole build and one restart", len(got), *restarts)
	}
}

// A download that goes quiet for longer than buildIdle is given up, the old build is kept, and no temp file is left.
func TestAStalledBuildDownloadIsGivenUp(t *testing.T) {
	skipOffLinux(t)
	defer func(old time.Duration) { buildIdle = old }(buildIdle)
	buildIdle = 100 * time.Millisecond
	body := []byte("NEW BUILD")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "9")
		w.Header().Set("X-SYP-Sha256", sha(body))
		w.Header().Set("X-SYP-Version", "B")
		_, _ = w.Write(body[:3])
		w.(http.Flusher).Flush()
		<-release
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err == nil {
		t.Fatal("updateFromGate = nil; want the stalled download given up")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("executable %q, restarts %v; want the old build kept and no restart", got, *restarts)
	}
	assertNoBuildTemp(t, filepath.Dir(exe))
}

// A build with no length, or one longer than the size a worker takes, is refused before anything is written.
func TestABuildWithoutALengthOrTooLargeIsRefused(t *testing.T) {
	skipOffLinux(t)
	defer func(old int64) { maxBuildBytes = old }(maxBuildBytes)
	maxBuildBytes = 100
	body := []byte(strings.Repeat("C", 200))
	cases := map[string]bool{"too large": false, "no length": true}
	for name, chunked := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-SYP-Sha256", sha(body))
				w.Header().Set("X-SYP-Version", "B")
				if !chunked {
					w.Header().Set("Content-Length", "200")
				} else {
					w.Header().Set("Transfer-Encoding", "chunked")
					w.(http.Flusher).Flush()
				}
				_, _ = w.Write(body)
			}))
			t.Cleanup(srv.Close)
			c := &Client{Version: "A", Out: io.Discard}
			exe, restarts := oldBuild(t, c)
			if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err == nil {
				t.Fatal("updateFromGate = nil; want the build refused")
			}
			if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
				t.Errorf("executable %q, restarts %v; want the old build kept", got, *restarts)
			}
			assertNoBuildTemp(t, filepath.Dir(exe))
		})
	}
}

// A build whose version is this worker's own is not swapped in, even when the server's version differs from the one
// the worker was told about.
func TestAnUpdateToThisWorkersOwnVersionIsNotSwapped(t *testing.T) {
	skipOffLinux(t)
	body := []byte("SAME VERSION")
	srv := buildServer(t, body, sha(body), "A", nil, nil)
	c := &Client{Version: "A", Out: io.Discard, Address: srv.URL}
	exe, restarts := oldBuild(t, c)
	c.base, c.token = srv.URL, "tok"
	if err := c.swapBuild(context.Background(), srv.URL, "tok"); err == nil {
		t.Fatal("swapBuild = nil; want the same version refused")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("executable %q, restarts %v; want it untouched", got, *restarts)
	}
	assertNoBuildTemp(t, filepath.Dir(exe))
}

// A job slot taken by a running job does not hold a stopping worker: a gate update that is stopped while it waits for
// the job exits, and it neither swaps nor re-execs.
func TestAGateUpdateStoppedWhileWaitingForAJobExits(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	srv := buildServer(t, body, sha(body), "B", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	c.jobSlot() <- struct{}{} // a job is running
	defer func() { <-c.jobSlot() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.updateFromGate(ctx, srv.URL, "tok") }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("updateFromGate = %v; want the stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("updateFromGate kept waiting after the stop")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("executable %q, restarts %v; want the old build and no restart", got, *restarts)
	}
}

// A worker sweeps the temp files an interrupted update left in its folder at start, and nothing else.
func TestAStartSweepsStaleBuildTemps(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "syp")
	if err := os.WriteFile(exe, []byte("OLD BUILD"), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, ".syp-update-123")
	if err := os.WriteFile(stale, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{Version: "A"}
	c.exe = func() (string, error) { return exe, nil }
	c.sweepBuildTemps()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the stale temp file is still there (%v); want it swept", err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Errorf("the executable was touched: %v", err)
	}
}

func assertNoBuildTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".syp-update-") {
			t.Errorf("a temp file %s was left beside the executable", e.Name())
		}
	}
}

// A download that fails leaves no connection open: after several failed downloads the server sees every connection closed.
func TestFailedBuildDownloadsLeaveNoConnectionsOpen(t *testing.T) {
	skipOffLinux(t)
	var open int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "not here")
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			atomic.AddInt64(&open, 1)
		case http.StateClosed, http.StateHijacked:
			atomic.AddInt64(&open, -1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	c := &Client{Version: "A", Out: io.Discard}
	exe := filepath.Join(t.TempDir(), "syp")
	for i := 0; i < 5; i++ {
		if _, _, err := c.fetchBuild(context.Background(), srv.URL, "tok", exe); err == nil {
			t.Fatal("fetchBuild = nil; want the failed download")
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt64(&open) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := atomic.LoadInt64(&open); n != 0 {
		t.Errorf("%d connections still open after five failed downloads; want none", n)
	}
}

// A download that never sends a byte is given up after buildIdle, not left waiting.
func TestANoByteBuildDownloadIsGivenUp(t *testing.T) {
	skipOffLinux(t)
	defer func(old time.Duration) { buildIdle = old }(buildIdle)
	buildIdle = 100 * time.Millisecond
	body := []byte("NEW BUILD")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "9")
		w.Header().Set("X-SYP-Sha256", sha(body))
		w.Header().Set("X-SYP-Version", "B")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-release
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err == nil {
		t.Fatal("updateFromGate = nil; want the silent download given up")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("executable %q, restarts %v; want the old build kept and no restart", got, *restarts)
	}
	assertNoBuildTemp(t, filepath.Dir(exe))
}

// Guard 1: a transport the download makes for itself does not keep connections alive.
func TestTheBuildTransportWithoutAWorkerTransportHasNoKeepAlives(t *testing.T) {
	c := &Client{Version: "A"}
	tr, ok := c.buildHTTP().Transport.(*http.Transport)
	if !ok || !tr.DisableKeepAlives {
		t.Fatalf("build transport = %T keep-alives off %v; want its own transport with keep-alives off", c.buildHTTP().Transport, ok && tr.DisableKeepAlives)
	}
}

// Guard 2: with the worker's own transport (keep-alives on), a whole build read to the end leaves no idle connection
// behind: the server sees the connection closed.
func TestAFinishedBuildDownloadLeavesNoIdleConnection(t *testing.T) {
	skipOffLinux(t)
	body := []byte(strings.Repeat("W", 4096))
	var open int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Header().Set("X-SYP-Sha256", sha(body))
		w.Header().Set("X-SYP-Version", "B")
		_, _ = w.Write(body)
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			atomic.AddInt64(&open, 1)
		case http.StateClosed, http.StateHijacked:
			atomic.AddInt64(&open, -1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	c := &Client{Version: "A", Out: io.Discard, HTTP: &http.Client{Transport: &http.Transport{}}}
	tmp, _, err := c.fetchBuild(context.Background(), srv.URL, "tok", filepath.Join(t.TempDir(), "syp"))
	if err != nil {
		t.Fatalf("fetchBuild = %v; want the whole build", err)
	}
	_ = os.Remove(tmp)
	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt64(&open) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := atomic.LoadInt64(&open); n != 0 {
		t.Errorf("%d connections still open after a finished download; want none idle", n)
	}
}
