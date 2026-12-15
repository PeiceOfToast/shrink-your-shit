// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// TestRunSourceCheckKeepsADamagedOriginal: the original is decoded before anything is written
// (L-SAFE-4); damage above the budget keeps it with its reason, and no encoder ever runs.
func TestRunSourceCheckKeepsADamagedOriginal(t *testing.T) {
	root, src, info := libraryFile(t, "damaged.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	message := "The original file is damaged (14 damaged pictures of 500, 2.80%), so it is kept as it is and not converted."
	sf := &fakeSafety{source: safety.Verdict{
		OK: false, Code: safety.CodeOriginalDamaged, Message: message, NextAction: safety.NextKeepOriginal,
	}}
	bus := &recorder{}
	env := newEnv(m, sf, bus, starterFlow(t), nil)
	env.SafetyLog = safety.Recorder{JobID: 42}
	res := flow.Run(context.Background(), runInput(t, root, src), env)

	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != safety.CodeOriginalDamaged {
		t.Fatalf("result = %+v, want bigger_kept %s", res, safety.CodeOriginalDamaged)
	}
	// No step began: the check kept the original before anything was encoded. The steps get no end
	// saying they did work, so the page says "Skipped" and not "Done" under a step that never ran.
	var ends, runEnds []events.Event
	for _, e := range bus.all() {
		switch e.Kind {
		case events.KindStepEnd:
			ends = append(ends, e)
		case events.KindRunEnd:
			runEnds = append(runEnds, e)
		}
	}
	if len(ends) != 0 {
		t.Errorf("step ends = %+v; want none, since no step began", ends)
	}
	// The reason is said once, by the job's decision line ("Original kept · <reason>"); the run end
	// would say it a second time under the last step.
	if len(runEnds) != 1 {
		t.Fatalf("run ends = %+v; want one", runEnds)
	}
	if runEnds[0].Message != "" {
		t.Errorf("run end message = %q; want none, the decision line carries the reason", runEnds[0].Message)
	}
	if res.Message != message {
		t.Errorf("message = %q, want the check's sentence", res.Message)
	}
	if got := len(m.Argvs()); got != 0 {
		t.Errorf("%d encoder runs; a damaged original must never be converted", got)
	}
	if len(sf.staged) != 0 {
		t.Errorf("staged %d times; nothing may be written", len(sf.staged))
	}
	if sf.sourceCalls != 1 || sf.gotSource.Path != src {
		t.Errorf("source check calls = %d for %q; want one for the original", sf.sourceCalls, sf.gotSource.Path)
	}
	if sf.gotRecorder.JobID != 42 {
		t.Errorf("recorder job = %d; want the run's job so the check is in the job log", sf.gotRecorder.JobID)
	}
}

// TestRunSourceCheckUnavailableIsRetried: a check that could not run is not a "no" (L-SAFE-1); the
// job retries and nothing is converted.
func TestRunSourceCheckUnavailableIsRetried(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{sourceE: errors.New("ffmpeg: not found")}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, &recorder{}, starterFlow(t), nil))

	if res.Outcome != flow.OutcomeMayPass || res.Reason != "check.unavailable" {
		t.Fatalf("result = %+v, want may_pass check.unavailable", res)
	}
	if got := len(m.Argvs()); got != 0 {
		t.Errorf("%d encoder runs; nothing is converted when the original could not be checked", got)
	}
}
