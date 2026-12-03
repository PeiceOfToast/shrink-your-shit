// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// wakeSource is a worker's queue for the detector-wake test: it hands out what was pushed and records nothing else.
type wakeSource struct {
	mu    sync.Mutex
	queue []worker.Work
}

func (s *wakeSource) Claim(ctx context.Context, workerID string) (*worker.Work, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil, nil
	}
	w := s.queue[0]
	s.queue = s.queue[1:]
	return &w, nil
}

func (s *wakeSource) Finish(ctx context.Context, id int64, attempt int, r jobs.Result) error {
	return nil
}
func (s *wakeSource) Requeue(ctx context.Context, id int64, why string) error { return nil }
func (s *wakeSource) Cancel(ctx context.Context, id int64) error              { return nil }
func (s *wakeSource) Running(ctx context.Context, id int64) (bool, error)     { return true, nil }

func (s *wakeSource) push(w worker.Work) {
	s.mu.Lock()
	s.queue = append(s.queue, w)
	s.mu.Unlock()
}

// TestTheFirstDetectorPassWakesTheWorkerToItsNewCount is review2-encoders' FAIL: a saved list whose processor entry is
// 0 — the page's normal shape on a machine with a working card — boots the worker at 0 files at once, because the
// detector has no pass yet. Waiting for the card's test is right; waiting afterwards for the supervisor's tick is not.
// The first pass finishing must wake the worker, and a file queued before it must start then, with a tick of an hour.
func TestTheFirstDetectorPassWakesTheWorkerToItsNewCount(t *testing.T) {
	wkStore := openWorkerStore(t)
	ctx := context.Background()
	local, err := wkStore.Get(ctx, workers.LocalID)
	if err != nil {
		t.Fatal(err)
	}
	// cpu 0 + card 1 saved: the card carries the work and the processor is off, as the page leaves it on a machine
	// with a working card.
	local.Encoders = workers.EncoderSetting{Custom: []workers.Encoder{
		{Family: "nvenc", Slots: 1},
		{Family: "cpu", Slots: 0},
	}}
	if err := wkStore.Save(ctx, local); err != nil {
		t.Fatal(err)
	}

	// A detector over a card that passes its test: the media is a fake, so the pass answers at once.
	dir := t.TempDir()
	card := filepath.Join(dir, "nvidia0")
	if err := os.WriteFile(card, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cand := hw.Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc", Device: card}
	m := &fake.Media{
		Runs: []fake.RunScript{{}},
		Probes: map[string]media.Info{
			filepath.Join(dir, cand.Encoder+".test.mkv"): {Video: []media.VideoTrack{{Codec: "hevc", Encoder: "hevc_nvenc"}}},
		},
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	d := hw.NewDetector(m, dir, []hw.Candidate{cand}, nil)

	started := make(chan int64, 1)
	src := &wakeSource{}
	w := worker.New(worker.Config{
		Slots:    configuredSlots(local, nil), // 0 until the detector's first pass
		SlotsNow: liveSlots(wkStore, func() []hw.FamilyReport { return reportsOf(d) }, configuredSlots(local, nil)),
		Source:   src,
		Run: func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
			started <- in.JobID
			return flow.Result{Outcome: flow.OutcomeSmaller}
		},
		// An hour: only the pass's wake can start the file inside the test's time, not the supervisor's tick.
		Tick: time.Hour,
	})
	d.WithWake(w.Wake)
	done := make(chan struct{})
	go func() {
		w.Run(runCtx)
		close(done)
	}()
	defer func() {
		stop()
		<-done
	}()
	src.push(worker.Work{Job: jobs.Job{ID: 1, Attempt: 1}, In: flow.RunInput{JobID: 1, Attempt: 1}})

	// No pass yet: the row resolves to 0 files at once, so the queue is held.
	select {
	case id := <-started:
		t.Fatalf("job %d started before the detector's first pass; the saved count was 0", id)
	case <-time.After(150 * time.Millisecond):
	}

	// The first pass finds the card: the count becomes 1, and the wake must start the waiting file now.
	d.Start(runCtx)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the queued job did not start when the detector's first pass finished; the pass did not wake the worker")
	}
}
