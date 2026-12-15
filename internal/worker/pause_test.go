// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// blockingRun starts each file and holds it until release, or until its context ends (a Stop now).
func blockingRun(started chan<- int64, release <-chan struct{}) RunFunc {
	return func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
		started <- in.JobID
		select {
		case <-release:
			return flow.Result{Outcome: flow.OutcomeSmaller}
		case <-ctx.Done():
			return flow.Result{Outcome: flow.OutcomeCancelled}
		}
	}
}

// TestPauseFinishLetsTheRunningFileEndAndClaimsNothingNew: Pause (finish) lets the file that is running end as
// done, and no other file is claimed while the worker is paused.
func TestPauseFinishLetsTheRunningFileEndAndClaimsNothingNew(t *testing.T) {
	src := &fakeSource{}
	started := make(chan int64, 4)
	release := make(chan struct{})
	w := New(Config{Source: src, Run: blockingRun(started, release), Tick: 5 * time.Millisecond})
	stop := start(t, w)
	defer stop()

	src.push(job(1))
	<-started
	// Empty polls before the push also count as claims, so the baseline is taken at the pause, not assumed to be 1.
	_, _, _, claimsAtPause := src.snapshot()
	if err := w.Pause(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if st := w.Status(); !st.Paused || st.Finishing != 1 {
		t.Fatalf("status = %+v, want paused with 1 file finishing", st)
	}
	src.push(job(2))
	src.push(job(3))
	close(release)
	waitFor(t, "the running file to finish", func() bool {
		f, _, _, _ := src.snapshot()
		return len(f) == 1
	})
	time.Sleep(50 * time.Millisecond)
	f, requeued, cancelled, claims := src.snapshot()
	if f[0].Verdict != jobs.VerdictDone || len(requeued) != 0 || len(cancelled) != 0 {
		t.Errorf("result %+v, requeued %v, cancelled %v; want the running file done and nothing else", f[0], requeued, cancelled)
	}
	if claims != claimsAtPause {
		t.Errorf("claims = %d, want %d (no claim after the pause): the paused worker takes no new file", claims, claimsAtPause)
	}
	if st := w.Status(); st.Finishing != 0 {
		t.Errorf("finishing = %d after the file ended", st.Finishing)
	}
}

// TestStopNowRequeuesTheRunningFileWithoutATry: Pause (stop now) cancels the running file, and its job goes back to
// waiting through Requeue, never through Finish or Cancel.
func TestStopNowRequeuesTheRunningFileWithoutATry(t *testing.T) {
	src := &fakeSource{}
	started := make(chan int64, 4)
	release := make(chan struct{})
	defer close(release)
	w := New(Config{Source: src, Run: blockingRun(started, release), Tick: 5 * time.Millisecond})
	stop := start(t, w)
	defer stop()

	src.push(job(7))
	<-started
	if err := w.Pause(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stopped file to go back to waiting", func() bool {
		_, requeued, _, _ := src.snapshot()
		return len(requeued) == 1
	})
	f, requeued, cancelled, _ := src.snapshot()
	if len(f) != 0 || len(cancelled) != 0 {
		t.Errorf("finished %v, cancelled %v; a stop now is not a result or a cancel", f, cancelled)
	}
	if !strings.Contains(requeued[0], "pause") {
		t.Errorf("requeue reason = %q, want it to name the pause", requeued[0])
	}
}

// TestResumeClaimsAgain: after a pause, Resume lets the worker take the next file.
func TestResumeClaimsAgain(t *testing.T) {
	src := &fakeSource{}
	started := make(chan int64, 4)
	release := make(chan struct{})
	close(release)
	w := New(Config{Source: src, Run: blockingRun(started, release), Tick: 5 * time.Millisecond})
	ctx := context.Background()
	if err := w.Pause(ctx, true); err != nil {
		t.Fatal(err)
	}
	stop := start(t, w)
	defer stop()

	src.push(job(1))
	time.Sleep(30 * time.Millisecond)
	if _, _, _, claims := src.snapshot(); claims != 0 {
		t.Fatalf("claims = %d while paused, want 0", claims)
	}
	if err := w.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file to run after the resume", func() bool {
		f, _, _, _ := src.snapshot()
		return len(f) == 1
	})
	if st := w.Status(); st.Paused {
		t.Errorf("status = %+v after resume, want not paused", st)
	}
}

// TestPauseAllAndStartAll: pause for all holds the worker; start for all lifts it, and the worker's own pause (if any)
// still holds.
func TestPauseAllAndStartAll(t *testing.T) {
	ctx := context.Background()
	w := New(Config{Source: &fakeSource{}, Run: blockingRun(make(chan int64, 1), make(chan struct{})), Tick: time.Millisecond})
	if err := w.PauseAll(ctx, true); err != nil {
		t.Fatal(err)
	}
	if st := w.Status(); !st.Paused || !st.PausedGlobally {
		t.Fatalf("status = %+v after pause all, want paused globally", st)
	}
	if err := w.Pause(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := w.StartAll(ctx); err != nil {
		t.Fatal(err)
	}
	if st := w.Status(); !st.Paused || st.PausedGlobally {
		t.Errorf("status = %+v after start all with an own pause, want still paused by its own pause", st)
	}
	if err := w.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if st := w.Status(); st.Paused {
		t.Errorf("status = %+v after resume, want running", st)
	}
}

// TestPauseSurvivesAReopen: the stored pause is read when a worker starts, so a restart keeps it.
func TestPauseSurvivesAReopen(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg := Config{Source: &fakeSource{}, Run: blockingRun(make(chan int64, 1), make(chan struct{})), DB: db, WorkerID: "local", Tick: time.Millisecond}
	w := New(cfg)
	if err := w.Pause(ctx, true); err != nil {
		t.Fatal(err)
	}
	again := New(cfg)
	if st := again.Status(); !st.Paused {
		t.Errorf("status after a restart = %+v, want the pause kept", st)
	}
	if err := again.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if st := New(cfg).Status(); st.Paused {
		t.Errorf("status after resume and a restart = %+v, want running", st)
	}
}
