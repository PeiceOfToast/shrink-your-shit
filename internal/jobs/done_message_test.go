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
	cases := []struct {
		name string
		r    Result
		want string
	}{
		{"smaller", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000},
			"73% smaller · 7.3 MB freed"},
		{"a bigger file is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, SizeAfter: 10_800_000},
			"8% bigger · original kept"},
		{"kept by a check", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, Reason: "original.damaged"},
			"Original kept"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneEventFor(t, c.r)
			if e.Message != c.want {
				t.Errorf("message = %q; want %q", e.Message, c.want)
			}
			if e.Reason != c.r.Outcome {
				t.Errorf("reason = %q; the outcome code must stay on the event", e.Reason)
			}
		})
	}
}

// doneEventFor runs a job to done with r and returns its done event.
func doneEventFor(t *testing.T, r Result) events.Event {
	t.Helper()
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	job := mustClaim(t, env, id)
	ch, stop := env.bus.Subscribe(events.Filter{Kind: events.KindDone, JobID: id})
	defer stop()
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
