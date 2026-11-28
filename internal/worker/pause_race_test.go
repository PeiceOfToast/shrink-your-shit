// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// TestStopNowInTheClaimWindowRequeuesWithoutRunning: a Stop now that lands after a claim returns and before the job is
// registered as running finds nothing to cancel. The job must still go back to waiting, and its file must never run.
func TestStopNowInTheClaimWindowRequeuesWithoutRunning(t *testing.T) {
	src := &fakeSource{}
	var once sync.Once
	var ran []int64
	var mu sync.Mutex
	run := func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
		mu.Lock()
		ran = append(ran, in.JobID)
		mu.Unlock()
		return flow.Result{Outcome: flow.OutcomeSmaller}
	}
	w := New(Config{Source: src, Run: run, Tick: 5 * time.Millisecond})
	w.cfg.afterClaim = func(Work) {
		once.Do(func() {
			if err := w.Pause(context.Background(), false); err != nil {
				t.Error(err)
			}
		})
	}
	stop := start(t, w)
	defer stop()

	src.push(job(9))
	waitFor(t, "the claimed job to go back to waiting", func() bool {
		_, requeued, _, _ := src.snapshot()
		return len(requeued) == 1
	})
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 0 {
		t.Fatalf("the file ran %v after a Stop now in its claim window; it must not run", ran)
	}
	f, requeued, cancelled, _ := src.snapshot()
	if len(f) != 0 || len(cancelled) != 0 {
		t.Errorf("finished %v, cancelled %v; the job must only be requeued", f, cancelled)
	}
	if len(requeued) == 1 && requeued[0] == "" {
		t.Errorf("requeue reason is empty")
	}
}
