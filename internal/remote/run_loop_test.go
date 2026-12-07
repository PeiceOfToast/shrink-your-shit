// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// Run returns only after its job loop has returned. The loop is held open here, and it is released a little after Run
// starts waiting: Run must not return before that.
func TestRunWaitsForItsJobLoop(t *testing.T) {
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
	release := make(chan struct{})
	var released atomic.Bool
	go func() {
		time.Sleep(200 * time.Millisecond)
		released.Store(true)
		close(release)
	}()
	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard,
		Answer:   func() (hw.Answer, bool) { return hw.Answer{}, false },
		loopHook: func() { <-release }}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Run(ctx); err == nil {
		t.Fatal("a refused saved token ended the run with no error")
	}
	if !released.Load() {
		t.Fatal("Run returned while its job loop was still running")
	}
}

// A join the server answers 429 (too many requests) is not a final stop: the run ends with an ordinary error, which
// exits 1, so the service starts it again. It is not exit 3, which would leave the service stopped.
func TestAJoinRateLimitIsNotAFinalStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/worker/v2/join" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"code":"too_many_tries","message":"Wait a while, then try again."}}`)
	}))
	t.Cleanup(srv.Close)
	c := &Client{Address: srv.Listener.Addr().String(), Name: "Den PC", Version: "test", WorkDir: t.TempDir(),
		Out: io.Discard, HeartbeatEvery: 5 * time.Millisecond, PollEvery: 5 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.Run(ctx)
	if ctx.Err() != nil {
		t.Fatal("Run did not return on its own")
	}
	if err == nil {
		t.Fatal("a rate-limited join ended the run with no error")
	}
	if StopsForGood(err) {
		t.Fatalf("a rate-limited join is a final stop (%v); it must be an ordinary error that the service retries", err)
	}
}
