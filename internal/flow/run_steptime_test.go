// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// TestRunStepEndsCarryEachStepsOwnTime: a step's end says how long that step took. The ends are
// written together when the run finishes, so each step's time is kept as the run goes: a damaged
// original once showed Video, Audio and Save all taking the job's whole time, though Audio's own
// work is a copy inside the encode and Save's is the placing at the end.
func TestRunStepEndsCarryEachStepsOwnTime(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info},
		Runs: []fake.RunScript{{Progress: []media.Progress{{OutTime: 10 * time.Second}, {OutTime: 20 * time.Second}}}}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	now := time.Unix(0, 0)
	env := newEnv(m, sf, bus, starterFlow(t), nil)
	env.Now = func() time.Time { return now }
	// The encode's two progress blocks stand in for the time the encode takes, and the placement for
	// the save step's own last moment.
	env.Progress = func(media.Progress) { now = now.Add(20 * time.Second) }
	sf.beforePlace = func() { now = now.Add(500 * time.Millisecond) }
	res := flow.Run(context.Background(), runInput(t, root, src), env)
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v; want smaller", res)
	}
	ends := map[string]events.Event{}
	var runEnd events.Event
	for _, e := range bus.all() {
		switch e.Kind {
		case events.KindStepEnd:
			ends[e.StepID] = e
		case events.KindRunEnd:
			runEnd = e
		}
	}
	if got := ends["video"].DurationMS; got != 40_000 {
		t.Errorf("video step = %d ms; want its own 40,000", got)
	}
	if got := ends["audio"].DurationMS; got != 0 {
		t.Errorf("audio step = %d ms; want 0 (the copy is the encode's, under Video)", got)
	}
	if got := ends["save"].DurationMS; got != 500 {
		t.Errorf("save step = %d ms; want its own 500", got)
	}
	if got := runEnd.DurationMS; got != 40_500 {
		t.Errorf("run = %d ms; want the whole 40,500", got)
	}
}
