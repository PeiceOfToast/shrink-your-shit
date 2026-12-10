// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// TestDoneEventSaysWhatHappened: the line a person reads is a sentence with the sizes, in the words
// the Summary uses, not the stored outcome code ("smaller"/"bigger_kept"). The code stays the
// event's reason, where retry decisions and the page's buttons read it.
func TestDoneEventSaysWhatHappened(t *testing.T) {
	const keptReason = "The result did not decode cleanly, so the original was kept."
	cases := []struct {
		name     string
		r        Result
		warnings int
		want     string
	}{
		{"smaller, bytes", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400}, 0,
			"60% smaller · 600 B freed"},
		{"smaller, MB", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000}, 0,
			"73% smaller · 7.3 MB freed"},
		{"smaller, GB", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000_000, SizeAfter: 4_000_000_000}, 0,
			"60% smaller · 6.0 GB freed"},
		{"a bigger file is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, SizeAfter: 10_800_000}, 0,
			"8% bigger · original kept"},
		{"a bigger file replaced anyway", Result{Verdict: VerdictDone, Outcome: "bigger_replaced", SizeBefore: 10_000_000, SizeAfter: 10_800_000}, 0,
			"8% bigger · replaced anyway"},
		{"the same size is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, SizeAfter: 10_000_000}, 0,
			"Same size · original kept"},
		{"one byte bigger on a big file is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000_000, SizeAfter: 10_000_000_001}, 0,
			"Less than 1% bigger · original kept"},
		{"kept by a check, with its reason", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, Reason: keptReason}, 0,
			"Original kept · " + keptReason},
		{"one warning", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000}, 1,
			"73% smaller · 7.3 MB freed · 1 warning"},
		{"two warnings", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, Reason: keptReason}, 2,
			"Original kept · " + keptReason + " · 2 warnings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneEventFor(t, c.r, c.warnings)
			if e.Message != c.want {
				t.Errorf("message = %q; want %q", e.Message, c.want)
			}
			if e.Reason != c.r.Outcome {
				t.Errorf("reason = %q; the outcome code must stay on the event", e.Reason)
			}
		})
	}
}

// doneEventFor runs a job to done with r, after warnings warning lines, and returns its done event.
func doneEventFor(t *testing.T, r Result, warnings int) events.Event {
	t.Helper()
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	job := mustClaim(t, env, id)
	ch, stop := env.bus.Subscribe(events.Filter{Kind: events.KindDone, JobID: id})
	defer stop()
	for i := 0; i < warnings; i++ {
		if err := env.bus.Emit(events.Event{JobID: id, Attempt: job.Attempt, Kind: events.KindWarning,
			Level: events.LevelWarn, Message: "a warning line"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.q.Finish(ctx, id, job.Attempt, r); err != nil {
		t.Fatalf("finish: %v", err)
	}
	select {
	case e := <-ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no done event")
		return events.Event{}
	}
}
