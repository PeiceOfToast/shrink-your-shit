// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// writeTools puts the named tools in dir as runnable files, as the installer's folder holds them. On Windows a tool
// is ffmpeg.exe and LookPath never finds an extensionless file, so the fake carries the suffix the real one has.
func writeTools(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// withTools gives a test a tool folder holding both tools, so a test about the claim loop's own work does not depend
// on ffmpeg being installed on the machine running it. A test that wants to see the missing-tool refusal sets its own.
func withTools(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeTools(t, dir, "ffmpeg", "ffprobe")
	media.SetToolDir(dir)
	t.Cleanup(func() { media.SetToolDir("") })
}

// TestAMachineWithoutTheToolsTakesNoJob: a machine that cannot start ffmpeg or ffprobe claims nothing, because every
// job would fail at its first step. It says which tool is missing, once, and the Workers page hears it on the next
// heartbeat. With both tools there it claims again.
func TestAMachineWithoutTheToolsTakesNoJob(t *testing.T) {
	defer media.SetToolDir("")
	dir := t.TempDir()
	media.SetToolDir(dir)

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
		t.Fatalf("%d claims with no tools in the tool folder; want none", n)
	}
	if why := c.holdingBack(); why == nil || why.Code != "missing_tool" || why.Message != "Not taking work: ffmpeg not found." {
		t.Fatalf("the machine's reason with no tools = %+v; want missing_tool naming ffmpeg", why)
	}
	if n := strings.Count(out.String(), "Not taking work: ffmpeg not found."); n != 1 {
		t.Fatalf("the missing-tool line was said %d times; want once: %s", n, out)
	}

	// Only one tool is not enough: ffprobe reads every file the run makes.
	writeTools(t, dir, "ffmpeg")
	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	c.workLoop(ctx)
	cancel()
	if n := claims.Load(); n != 0 {
		t.Fatalf("%d claims with ffprobe missing; want none", n)
	}
	if why := c.holdingBack(); why == nil || why.Code != "missing_tool" || why.Message != "Not taking work: ffprobe not found." {
		t.Fatalf("the machine's reason with ffprobe missing = %+v; want missing_tool naming ffprobe", why)
	}

	// Both tools there: it takes work again, and the reason goes. The environment has no PATH and names the folder,
	// as a worker started by a unit that sets SYP_FFMPEG_DIR does.
	writeTools(t, dir, "ffprobe")
	t.Setenv("PATH", "")
	t.Setenv("SYP_FFMPEG_DIR", dir)
	media.SetToolDir(media.ResolveToolDir(""))
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	c.workLoop(ctx)
	cancel()
	if claims.Load() == 0 {
		t.Fatal("no claim once both tools were in the tool folder")
	}
	if why := c.holdingBack(); why != nil {
		t.Fatalf("the machine's reason with both tools = %+v; want none", why)
	}
	if n := strings.Count(out.String(), "work: taking work again."); n != 1 {
		t.Fatalf("the resume line was said %d times; want once: %s", n, out)
	}
}
