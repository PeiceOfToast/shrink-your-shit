// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// buildServer serves a build the way the server's build route does: the bytes, with the checksum and version headers.
// sum is sent as given, so a test can send a wrong one.
func buildServer(t *testing.T, body []byte, sum, version string, order *[]string, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/worker/v2/binary":
			if order != nil {
				mu.Lock()
				*order = append(*order, "binary")
				mu.Unlock()
			}
			w.Header().Set("X-SYP-Sha256", sum)
			w.Header().Set("X-SYP-Version", version)
			_, _ = w.Write(body)
		case "/api/worker/v2/claim":
			if order != nil {
				mu.Lock()
				*order = append(*order, "claim")
				mu.Unlock()
			}
			_, _ = io.WriteString(w, `{"job":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// oldBuild writes this program's stand-in executable and points the client at it. The restart stub records what it was
// asked to run and does not replace the test process.
func oldBuild(t *testing.T, c *Client) (exe string, restarts *[][]string) {
	t.Helper()
	dir := t.TempDir()
	exe = filepath.Join(dir, "syp")
	if err := os.WriteFile(exe, []byte("OLD BUILD"), 0o755); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	c.exe = func() (string, error) { return exe, nil }
	c.reexec = func(path string, argv []string) error {
		calls = append(calls, append([]string{path}, argv...))
		return nil
	}
	return exe, &calls
}

func skipOffLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the self-update runs on Linux only")
	}
}

// A build with the right checksum replaces the executable atomically, leaves no temp file, and re-execs with the same
// arguments.
func TestAnUpdateSwapsTheBuildAndRestartsWithTheSameArgs(t *testing.T) {
	skipOffLinux(t)
	newBuild := []byte("NEW BUILD")
	srv := buildServer(t, newBuild, sha(newBuild), "B", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.applyUpdate(context.Background(), srv.URL, "tok", "B"); err != nil {
		t.Fatalf("applyUpdate = %v; want the build swapped in", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil || string(got) != string(newBuild) {
		t.Fatalf("the executable = %q (%v); want the new build", got, err)
	}
	info, err := os.Stat(exe)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("the new executable's mode = %v (%v); want 0755", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Errorf("the folder has %d entries; want only the executable (no temp file left)", len(entries))
	}
	if len(*restarts) != 1 || (*restarts)[0][0] != exe || len((*restarts)[0]) != len(os.Args)+1 {
		t.Fatalf("restart calls = %v; want one re-exec of %s with the same arguments", *restarts, exe)
	}
	if c.wantedUpdate() != "" || c.updateReport() != nil {
		t.Errorf("after the update: wanted %q, state %+v; want nothing left to do", c.wantedUpdate(), c.updateReport())
	}
}

// A build whose checksum does not match is not used: the old executable stays byte-identical, no temp file is left, and
// the worker reports the failure.
func TestAChecksumMismatchKeepsTheOldBuild(t *testing.T) {
	skipOffLinux(t)
	srv := buildServer(t, []byte("NEW BUILD"), sha([]byte("something else")), "B", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.applyUpdate(context.Background(), srv.URL, "tok", "B"); err == nil {
		t.Fatal("applyUpdate with a wrong checksum = nil; want a refusal")
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "OLD BUILD" {
		t.Errorf("the executable changed to %q; want the old build byte for byte", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Errorf("the folder has %d entries; want the executable alone (the temp file must be removed)", len(entries))
	}
	if len(*restarts) != 0 {
		t.Errorf("a failed update re-exec'd: %v", *restarts)
	}
	st := c.updateReport()
	if st == nil || st.State != "failed" || st.Error == nil || !strings.Contains(*st.Error, "checksum") {
		t.Errorf("the reported state = %+v; want failed, saying the checksum did not match", st)
	}
}

// A folder the new build cannot be written in fails with that folder's path, and the old build stays.
func TestAnUnwritableFolderFailsWithThePath(t *testing.T) {
	skipOffLinux(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only folder, so the refusal cannot be shown here")
	}
	newBuild := []byte("NEW BUILD")
	srv := buildServer(t, newBuild, sha(newBuild), "B", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, _ := oldBuild(t, c)
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	err := c.applyUpdate(context.Background(), srv.URL, "tok", "B")
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("applyUpdate in a read-only folder = %v; want a failure naming %s", err, dir)
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" {
		t.Errorf("the old build changed to %q", got)
	}
}

// A failed update is not tried again for the same server version until an hour has passed; a new version is tried.
func TestAFailedUpdateIsNotRetriedForTheSameVersion(t *testing.T) {
	c := &Client{Version: "A", Out: io.Discard}
	c.noteServerVersion("B")
	if c.wantedUpdate() != "B" {
		t.Fatalf("wanted = %q; want B due", c.wantedUpdate())
	}
	c.setUpdate("failed", "B", os.ErrInvalid)
	c.noteServerVersion("B")
	if c.wantedUpdate() != "" {
		t.Errorf("the same version was wanted again straight after a failure: %q", c.wantedUpdate())
	}
	c.updMu.Lock()
	c.failedAt = time.Now().Add(-2 * time.Hour)
	c.updMu.Unlock()
	c.noteServerVersion("B")
	if c.wantedUpdate() != "B" {
		t.Errorf("after an hour the same version is wanted again: got %q, want B", c.wantedUpdate())
	}
	c.setUpdate("failed", "B", os.ErrInvalid)
	c.noteServerVersion("C")
	if c.wantedUpdate() != "C" {
		t.Errorf("a new server version is not tried at once: wanted %q, want C", c.wantedUpdate())
	}
}

// A dev build on either side never updates.
func TestDevVersionsNeverUpdate(t *testing.T) {
	if updateDue("dev", "B") || updateDue("A", "dev") || updateDue("A", "") {
		t.Fatal("updateDue says a dev build, or an unknown server version, should update")
	}
	if updateDue("A", "A") {
		t.Fatal("updateDue says the same version should update")
	}
	c := &Client{Version: "dev", Out: io.Discard}
	c.noteServerVersion("B")
	if c.wantedUpdate() != "" {
		t.Errorf("a dev build was asked to update to %q", c.wantedUpdate())
	}
}

// A worker the version gate refuses takes the server's build from the build route, the version from its header, and
// re-execs.
func TestAGatedWorkerTakesTheBuildFromTheHeader(t *testing.T) {
	skipOffLinux(t)
	newBuild := []byte("NEW BUILD")
	srv := buildServer(t, newBuild, sha(newBuild), "B", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err != nil {
		t.Fatalf("updateFromGate = %v; want the build taken", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(newBuild) {
		t.Errorf("the executable = %q; want the new build", got)
	}
	if len(*restarts) != 1 {
		t.Errorf("restart calls = %v; want one", *restarts)
	}
}

// A gated worker whose server reports its own version is not refused into an update: nothing changes.
func TestAGatedWorkerWithTheSameVersionIsNotUpdated(t *testing.T) {
	skipOffLinux(t)
	body := []byte("SAME")
	srv := buildServer(t, body, sha(body), "A", nil, nil)
	c := &Client{Version: "A", Out: io.Discard}
	exe, restarts := oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err == nil {
		t.Fatal("updateFromGate with the same version = nil; want the refusal to stand")
	}
	if got, _ := os.ReadFile(exe); string(got) != "OLD BUILD" || len(*restarts) != 0 {
		t.Errorf("the same-version build replaced the executable (%q) or re-exec'd (%v)", got, *restarts)
	}
}

// A gate-driven update does not re-exec in the middle of a job: it waits for the job (the job lock) to finish.
func TestAGateUpdateWaitsForTheRunningJob(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	var mu sync.Mutex
	var order []string
	srv := buildServer(t, body, sha(body), "B", &order, &mu)
	c := &Client{Version: "A", Out: io.Discard}
	_, restarts := oldBuild(t, c)
	c.jobSlot() <- struct{}{} // a job is running
	done := make(chan error, 1)
	go func() { done <- c.updateFromGate(context.Background(), srv.URL, "tok") }()
	// Wait until the build has been served, then give the rest of the update a clear window: with the job still
	// running it must not swap or re-exec.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		mu.Lock()
		served := len(order) > 0
		mu.Unlock()
		if served || time.Now().After(deadline) {
			break
		}
	}
	time.Sleep(200 * time.Millisecond)
	if len(*restarts) != 0 {
		t.Fatalf("restart calls during a job = %v; want none", *restarts)
	}
	<-c.jobSlot()
	if err := <-done; err != nil {
		t.Fatalf("updateFromGate = %v; want the update once the job ends", err)
	}
	if len(*restarts) != 1 {
		t.Errorf("restart calls after the job = %v; want one", *restarts)
	}
}

// A due update runs before the worker claims anything: the build is fetched first, then the loop claims again.
func TestAnUpdateRunsBeforeTheWorkerClaims(t *testing.T) {
	skipOffLinux(t)
	withTools(t)
	var mu sync.Mutex
	var order []string
	bad := []byte("NEW BUILD")
	srv := buildServer(t, bad, sha([]byte("other")), "B", &order, &mu)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Claim reads Address (not base), so the stub must be the address too; a short ClaimEvery keeps the test quick.
	c := &Client{Version: "A", Out: io.Discard, WorkDir: t.TempDir(), Address: srv.URL, ClaimEvery: 5 * time.Millisecond}
	exe, _ := oldBuild(t, c)
	c.base, c.token = srv.URL, "tok"
	c.noteServerVersion("B")
	go func() {
		for {
			mu.Lock()
			seen := len(order)
			mu.Unlock()
			if seen >= 3 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	c.workLoop(ctx)
	mu.Lock()
	defer mu.Unlock()
	if len(order) == 0 || order[0] != "binary" {
		t.Fatalf("the first call was %v; want the build fetched before any claim", order)
	}
	_ = exe
}

// An update says where it is going before it re-execs, so a successful update leaves a line the log can show.
func TestAnUpdateSaysWhereItIsGoing(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	srv := buildServer(t, body, sha(body), "B", nil, nil)
	var out bytes.Buffer
	c := &Client{Version: "A", Out: &out}
	oldBuild(t, c)
	if err := c.updateFromGate(context.Background(), srv.URL, "tok"); err != nil {
		t.Fatalf("updateFromGate = %v", err)
	}
	if !strings.Contains(out.String(), "update: moving to B\n") {
		t.Errorf("output = %q; want the line before the re-exec", out.String())
	}
}

// A failed update in the work loop is logged once, by the loop, and the loop goes back to work.
func TestAFailedUpdateIsLoggedOnce(t *testing.T) {
	skipOffLinux(t)
	withTools(t)
	var mu sync.Mutex
	var order []string
	bad := []byte("NEW BUILD")
	srv := buildServer(t, bad, sha([]byte("other")), "B", &order, &mu)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	c := &Client{Version: "A", Out: &out, WorkDir: t.TempDir(), Address: srv.URL, ClaimEvery: 5 * time.Millisecond}
	oldBuild(t, c)
	c.base, c.token = srv.URL, "tok"
	c.noteServerVersion("B")
	go func() {
		for {
			mu.Lock()
			seen := len(order)
			mu.Unlock()
			if seen >= 2 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	c.workLoop(ctx)
	if n := strings.Count(out.String(), "update: "); n != 1 {
		t.Errorf("the failed update was logged %d times; want once: %q", n, out.String())
	}
}
