// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// A run's log lines carry the step they belong to, and a step that decided to do nothing says so.
// This is what lets the Job log page put the encode's command under Video and the save under Save
// instead of all three under the last step that started.
func TestAJobsLogCarriesEachLinesStepAndAStepThatDidNothing(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	emit := func(ev events.Event) {
		ev.JobID = j.ID
		ev.Attempt = j.Attempt
		if err := f.e.bus.Emit(ev); err != nil {
			t.Fatal(err)
		}
	}
	step := func(kind events.Kind, id, name string, index int, msg string) {
		emit(events.Event{Kind: kind, Level: events.LevelInfo, StepID: id, StepName: name, StepIndex: index, Message: msg})
	}
	step(events.KindStepStart, "video", "Video", 1, "1. Video")
	emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: "video", StepName: "Video",
		StepIndex: 1, Port: "work", PortLabel: "Converting to HEVC", Message: "Converting to HEVC"})
	// The engine ends the step a run failed in at error level; that is what marks it failed.
	emit(events.Event{Kind: events.KindStepEnd, Level: events.LevelError, StepID: "video", StepName: "Video",
		StepIndex: 1, Message: "1. Video"})
	step(events.KindStepStart, "audio", "Audio", 2, "2. Audio")
	emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: "audio", StepName: "Audio",
		StepIndex: 2, Port: "nothing", PortLabel: "Copying the sound", Message: "Copying the sound"})
	step(events.KindStepEnd, "audio", "Audio", 2, "2. Audio")
	step(events.KindStepStart, "save", "Save", 3, "3. Save")
	step(events.KindStepEnd, "save", "Save", 3, "3. Save")
	emit(events.Event{Kind: events.KindCommand, Level: events.LevelInfo, StepID: "video", StepName: "Video",
		StepIndex: 1, Message: "ffmpeg -i one.mkv"})
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictFail, Reason: "encode.failed", FailedStep: "video",
	}); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	if err := f.e.closeBus(); err != nil {
		t.Fatal(err)
	}

	// The steps say what each one did: the failed id matches the step's id, and a "nothing" decision
	// is not a "done".
	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", j.ID))
	if rec.Code != 200 {
		t.Fatalf("job detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail jobDetailJSON
	decodeInto(t, rec, &detail)
	if len(detail.Steps) != 3 {
		t.Fatalf("steps = %+v; want the run's three", detail.Steps)
	}
	for i, want := range []string{"failed", "nothing", "done"} {
		if got := detail.Steps[i].Outcome; got != want {
			t.Errorf("step %d (%s) = %q; want %q", i+1, detail.Steps[i].Name, got, want)
		}
	}

	// And the line says its step on the wire, so the page can group by it.
	rec = f.get(fmt.Sprintf("/api/v2/jobs/%d/events", j.ID))
	if rec.Code != 200 {
		t.Fatalf("job log: %d %s", rec.Code, rec.Body.String())
	}
	var lines []logEventJSON
	decodeInto(t, rec, &lines)
	for _, l := range lines {
		if l.Message == "ffmpeg -i one.mkv" {
			if l.StepIndex != 1 {
				t.Errorf("command line stepIndex = %d; want 1 (Video)", l.StepIndex)
			}
			return
		}
	}
	t.Fatalf("the command line is not in the log: %+v", lines)
}
