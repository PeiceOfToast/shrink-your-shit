// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Run returns only after the encoder detector it started has ended: no detector pass is left running after the caller
// has its answer. With no Answer set, Run starts the real detector, so this checks the detector's own goroutines in the
// dump taken right when Run returns.
func TestRunEndsItsDetectorBeforeItReturns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"worker_token","message":"This worker was removed, or its token is no longer valid. Pair it again."}}`)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: srv.URL, Name: "Den PC", Token: "stale", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}
	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Run(ctx); err == nil {
		t.Fatal("a refused saved token ended the run with no error")
	}
	if ctx.Err() != nil {
		t.Fatal("Run did not return on its own: it was still running at the 10 s limit")
	}
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	if strings.Contains(string(buf), "(*Detector)") {
		t.Fatalf("Run returned while its encoder detector was still running:\n%s", buf)
	}
}
