// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// fakeSharePause records the libraries the worker marked down.
type fakeSharePause struct {
	mu  sync.Mutex
	ids []int64
	err error
}

func (f *fakeSharePause) MarkShareDown(ctx context.Context, libraryID int64) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, libraryID)
	return time.Now(), f.err
}

func (f *fakeSharePause) marked() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.ids...)
}

// TestShareDroppedPutsTheFileBackNotFailed: a run that stopped because its share is not connected
// is a requeue, never a try: the job is put back waiting with the drop as its reason, the library's
// share pause is set, and no failure verdict is written (S3-7 §4, L-Q-5).
func TestShareDroppedPutsTheFileBackNotFailed(t *testing.T) {
	src := &fakeSource{queue: []Work{{
		Job: jobs.Job{ID: 4, Attempt: 1, LibraryID: 9},
		In:  flow.RunInput{JobID: 4, Attempt: 1, OnShare: true, SharePoint: "/mnt/share"},
	}}}
	sp := &fakeSharePause{}
	run := func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
		return flow.Result{
			Outcome: flow.OutcomeRequeue, Reason: flow.ReasonShareDropped,
			Message: "The share is not connected, so nothing was changed and the file waits until it is back.",
		}
	}
	w := New(Config{Source: src, Run: run, SharePause: sp, Tick: 5 * time.Millisecond})
	stop := start(t, w)
	defer stop()

	waitFor(t, "the job is put back", func() bool {
		_, requeued, _, _ := src.snapshot()
		return len(requeued) == 1
	})
	finished, requeued, cancelled, _ := src.snapshot()
	if len(finished) != 0 {
		t.Errorf("the job got a verdict %+v; a dropped share is a requeue, never a try", finished)
	}
	if len(cancelled) != 0 {
		t.Errorf("the job was cancelled: %v", cancelled)
	}
	if requeued[0] != flow.ReasonShareDropped {
		t.Errorf("requeue reason = %q, want %q", requeued[0], flow.ReasonShareDropped)
	}
	if got := sp.marked(); len(got) != 1 || got[0] != 9 {
		t.Errorf("the library marked down = %v, want [9]", got)
	}
}

// TestSharePauseMarkFailureStillRequeues: if the pause cannot be written the job is still put back,
// and the log says the library was not marked down.
func TestSharePauseMarkFailureStillRequeues(t *testing.T) {
	src := &fakeSource{queue: []Work{{Job: jobs.Job{ID: 5, Attempt: 1, LibraryID: 3}, In: flow.RunInput{JobID: 5}}}}
	sp := &fakeSharePause{err: errors.New("disk is full")}
	bus := &recorder{}
	run := func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
		return flow.Result{Outcome: flow.OutcomeRequeue, Reason: flow.ReasonShareDropped}
	}
	w := New(Config{Source: src, Run: run, SharePause: sp, Bus: bus, Tick: 5 * time.Millisecond})
	stop := start(t, w)
	defer stop()

	waitFor(t, "the job is put back", func() bool {
		_, requeued, _, _ := src.snapshot()
		return len(requeued) == 1
	})
	var sawMarkFailure bool
	for _, e := range bus.all() {
		if e.Code == "share.mark_failed" {
			sawMarkFailure = true
		}
	}
	if !sawMarkFailure {
		t.Errorf("no share.mark_failed event; events: %+v", bus.all())
	}
	if _, requeued, _, _ := src.snapshot(); requeued[0] != flow.ReasonShareDropped {
		t.Errorf("requeue reason = %q, want %q", requeued[0], flow.ReasonShareDropped)
	}
}

// TestAStillChangingFileDoesNotMarkTheShareDown: only a run that stopped for the share sets the
// share pause; any other requeue leaves the library's share state alone.
func TestAStillChangingFileDoesNotMarkTheShareDown(t *testing.T) {
	src := &fakeSource{queue: []Work{{Job: jobs.Job{ID: 6, Attempt: 1, LibraryID: 4}, In: flow.RunInput{JobID: 6}}}}
	sp := &fakeSharePause{}
	run := func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
		return flow.Result{Outcome: flow.OutcomeRequeue, Reason: "file.still_changing"}
	}
	w := New(Config{Source: src, Run: run, SharePause: sp, Tick: 5 * time.Millisecond})
	stop := start(t, w)
	defer stop()

	waitFor(t, "the job is put back", func() bool {
		_, requeued, _, _ := src.snapshot()
		return len(requeued) == 1
	})
	if got := sp.marked(); len(got) != 0 {
		t.Errorf("the share pause was set for a reason other than the share: %v", got)
	}
}
