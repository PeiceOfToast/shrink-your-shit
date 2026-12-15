// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A paired machine's work folder: a start takes the lease folders an earlier run left and nothing else, and the
// machine asks for no job while the folder has no room for one (proposal §2 PR 4, L-REM-8).

// TestSweepWorkTakesOnlyLeaseFolders: what an earlier run left goes, and a folder or file the work folder also
// holds stays: it may be one a person chose.
func TestSweepWorkTakesOnlyLeaseFolders(t *testing.T) {
	root := t.TempDir()
	left := filepath.Join(root, NewLeaseID())
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "one.mkv"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	keepDir := filepath.Join(root, "keep")
	keepFile := filepath.Join(root, "notes.txt")
	if err := os.MkdirAll(keepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepFile, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SweepWork(root); err != nil {
		t.Fatalf("sweep = %v", err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the lease folder an earlier run left is still there (%v)", err)
	}
	if _, err := os.Stat(keepDir); err != nil {
		t.Errorf("a folder that is not a lease's was removed: %v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Errorf("a file that is not a lease's was removed: %v", err)
	}
	// A work folder that does not exist yet is not a trouble: a start makes it.
	if err := SweepWork(filepath.Join(root, "not-made-yet")); err != nil {
		t.Errorf("sweeping a folder that is not there = %v", err)
	}
}

// TestAMachineWithNoRoomTakesNoJob: under DefaultMinFree the machine claims nothing and says so once; with the room
// there it claims again. The reason it gives is also what the Workers page hears on the next heartbeat.
func TestAMachineWithNoRoomTakesNoJob(t *testing.T) {
	// With no tool folder the loop would hold for the missing tool before it ever measured the room, so this test
	// gives it one; the missing-tool refusal has its own test.
	withTools(t)
	old := freeBytes
	t.Cleanup(func() { freeBytes = old })
	free := uint64(DefaultMinFree - 1)
	freeBytes = func(string) (uint64, error) { return free, nil }

	var claims atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/worker/v2/claim" {
			http.NotFound(w, r)
			return
		}
		claims.Add(1)
		_, _ = w.Write([]byte(`{"job":null}`))
	}))
	defer srv.Close()

	out := &strings.Builder{}
	c := &Client{Address: srv.URL, WorkDir: t.TempDir(), ClaimEvery: 10 * time.Millisecond, Out: out}
	c.token = "test-token"

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	c.workLoop(ctx)
	cancel()
	if n := claims.Load(); n != 0 {
		t.Fatalf("%d claims with no room in the work folder; want none", n)
	}
	if n := strings.Count(out.String(), "Not taking work: 2.1 GB free on "+c.WorkDir+", below the 2.1 GB it keeps free."); n != 1 {
		t.Fatalf("the low-room line was said %d times; want once: %s", n, out)
	}
	if why := c.holdingBack(); why == nil || why.Code != "low_disk" {
		t.Fatalf("the machine's reason while short of room = %+v; want low_disk", why)
	}

	free = DefaultMinFree
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	c.workLoop(ctx)
	cancel()
	if claims.Load() == 0 {
		t.Fatal("no claim once the work folder had room again")
	}
	if why := c.holdingBack(); why != nil {
		t.Fatalf("the machine's reason once it has room = %+v; want none", why)
	}
	if n := strings.Count(out.String(), "taking work again"); n != 1 {
		t.Fatalf("the resume line was said %d times; want once: %s", n, out)
	}
}
