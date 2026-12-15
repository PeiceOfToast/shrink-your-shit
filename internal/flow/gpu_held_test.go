// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// The picker takes the card's place when it chooses the card (cards: the picker takes the place it chooses). The
// encode must use that place. A second take on a family whose one place is held would wait forever, so each run here
// is bounded: a run that takes again fails inside the deadline instead of hanging the test.

// heldPick is a picker that takes the one Intel Quick Sync place itself and hands it to the job.
func heldPick(t *testing.T) (func(flow.Want) (flow.Attempt, error), *hw.Slot) {
	t.Helper()
	slot, ok := hw.TryTakeSlot("qsv", 1)
	if !ok {
		t.Fatal("could not hold the one Quick Sync place before the run")
	}
	t.Cleanup(slot.Release)
	return func(flow.Want) (flow.Attempt, error) {
		return flow.Attempt{Rungs: []encode.Rung{fullRung()}, Line: qsvLine, Slot: slot}, nil
	}, slot
}

// boundedRun is slottedRun with a deadline on the run and the slot count of one.
func boundedRun(t *testing.T, ctx context.Context, pick func(flow.Want) (flow.Attempt, error),
	gpuSlots func(encode.Family) int, tweak func(*fakeSafety)) (flow.Result, *slotWatcher) {
	t.Helper()
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sw := &slotWatcher{Media: m}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	if tweak != nil {
		tweak(sf)
	}
	env := newEnv(sw, sf, &recorder{}, starterFlow(t), &bytes.Buffer{})
	env.Pick = pick
	env.GPUSlots = gpuSlots
	return flow.Run(ctx, runInput(t, root, src), env), sw
}

// The job encodes on the card with the place the picker took: no second take, and the place is given back at the end.
func TestTheHeldPlaceIsUsedNotTakenAgain(t *testing.T) {
	pick, _ := heldPick(t)
	before := hw.Running("qsv")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, sw := boundedRun(t, ctx, pick, func(encode.Family) int { return 1 }, nil)
	if ctx.Err() != nil || res.Reason == "encode.slot_failed" {
		t.Fatalf("the run took the card's place again and waited (%s: %s)", res.Reason, res.Message)
	}
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if len(sw.during) != 1 || sw.during[0] != before {
		t.Errorf("places in use while the card encoded = %v, want %d (the held place, not a second one)", sw.during, before)
	}
	if n := hw.Running("qsv"); n != before-1 {
		t.Errorf("places after the job: %d, want %d (the held place given back)", n, before-1)
	}
}

// Every early exit after the pick gives the held place back, so the next pick gets it.
func TestEveryExitAfterThePickGivesTheHeldPlaceBack(t *testing.T) {
	cases := []struct {
		name     string
		gpuSlots func(encode.Family) int
		tweak    func(*fakeSafety)
	}{
		{"slots set to zero", func(encode.Family) int { return 0 }, nil},
		{"a later check stops the job", func(encode.Family) int { return 1 }, func(sf *fakeSafety) {
			sf.verify = safety.Verdict{OK: false}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pick, _ := heldPick(t)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			boundedRun(t, ctx, pick, c.gpuSlots, c.tweak)
			next, ok := hw.TryTakeSlot("qsv", 1)
			if !ok {
				t.Fatal("the held place was not given back: the next pick cannot take it")
			}
			next.Release()
		})
	}
}
