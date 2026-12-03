// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// A renew carries the running encode's position, so the server's stall watch can tell a frozen encode from one that
// is working (L-REM-5). The line is this machine's, so a missing position here is a server that never gets to judge.

type seenRenew struct {
	body RenewCall
	err  error
}

// TestARenewCarriesTheRunningEncodesPosition: the renew loop sends whatever position the run has, and the position
// stops being sent as soon as the encode ends. The run here writes the watch exactly as the engine's encode does:
// a block while it converts, nothing once it returns.
func TestARenewCarriesTheRunningEncodesPosition(t *testing.T) {
	var mu sync.Mutex
	var seen []seenRenew
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/worker/v2/renew":
			var in RenewCall
			err := json.NewDecoder(r.Body).Decode(&in)
			mu.Lock()
			seen = append(seen, seenRenew{body: in, err: err})
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"leaseUntil":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case "/api/worker/v2/finish":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, RenewEvery: 5 * time.Millisecond}
	c.token = "test-token"
	c.Runner = func(ctx context.Context, _ ClaimedJob, _ func(Event)) Result {
		c.watch.block(media.Progress{OutTime: 12 * time.Second, TotalSize: 345})
		time.Sleep(40 * time.Millisecond)
		c.watch.clear()
		return Result{Verdict: "done", Outcome: string(flow.OutcomeBiggerKept)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.runOne(ctx, ClaimedJob{ID: "42", Attempt: 1, LeaseID: "lease-1"})

	if p := c.watch.get(); p != nil {
		t.Errorf("the watch still holds %+v after the run; an encode that ended reports no position", p)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("no renew was sent, so the position never reached the server")
	}
	var carried int
	for _, s := range seen {
		if s.err != nil {
			t.Errorf("a renew body did not decode: %v", s.err)
			continue
		}
		if s.body.Progress == nil {
			continue
		}
		carried++
		if s.body.Progress.OutTimeUs != 12_000_000 || s.body.Progress.Size != 345 {
			t.Errorf("a renew carried %+v; want the encode's 12s and 345 bytes", *s.body.Progress)
		}
	}
	if carried == 0 {
		t.Errorf("none of the %d renews carried the running encode's position", len(seen))
	}
}

// TestAnEncodeThatEndsLeavesNoPosition: the engine's progress blocks go to the watch its run was built with, and
// an encode that returns — however it ends — clears it, so the upload that follows is never judged as a stall.
func TestAnEncodeThatEndsLeavesNoPosition(t *testing.T) {
	w := &progressWatch{}
	env := runEnv(nil, w, nil, nil)
	if env.Progress == nil {
		t.Fatal("the run has no progress sink, so an encode's position never reaches the renew")
	}
	env.Progress(media.Progress{OutTime: 3 * time.Second, TotalSize: 99})
	if p := w.get(); p == nil || p.OutTimeUs != 3_000_000 || p.Size != 99 {
		t.Fatalf("the watch holds %+v after a progress block; want the encode's position", p)
	}
	// The encode ends: the wrapped run function returns (here, because there is no such program) and the position
	// goes with it.
	funcs, ok := env.Media.(media.MediaFuncs)
	if !ok {
		t.Fatalf("the run's media is %T; want the funcs the watch was wrapped into", env.Media)
	}
	if _, err := funcs.RunFunc(context.Background(), []string{"syp-no-such-encoder-anywhere"}, func(media.Progress) {}); err == nil {
		t.Fatal("a missing encoder reported no error")
	}
	if p := w.get(); p != nil {
		t.Errorf("the watch still holds %+v after the encode returned", p)
	}
}
