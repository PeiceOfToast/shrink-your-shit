// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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

// emitStepEvents is the seeding an api test needs: the claimed job's id and attempt, emitted through the bus.
func emitStepEvents(t *testing.T, f *jobsFixture, j *jobs.Job) func(events.Event) {
	t.Helper()
	return func(ev events.Event) {
		ev.JobID = j.ID
		ev.Attempt = j.Attempt
		if err := f.e.bus.Emit(ev); err != nil {
			t.Fatal(err)
		}
	}
}

// A step's time is its own, not the job's. The ends are written together when the run finishes, so the time
// between a step's start and its end is the whole job's time: every step of a damaged original's run showed
// 59454 ms, though Audio's own work was a copy inside the encode and Save's was the placing at the end.
func TestEachStepEndCarriesItsOwnTime(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	setRunStartedAt(t, f.e, j.ID, stepTimesRecordedFrom.Add(time.Hour))
	emit := emitStepEvents(t, f, j)
	base := stepTimesRecordedFrom.Add(time.Hour)
	steps := []struct{ id, name string }{{"video", "Video"}, {"audio", "Audio"}, {"save", "Save"}}
	for i, s := range steps {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
	}
	// Every end is written at the run's last moment, and each says how long its own step worked.
	runEnd := base.Add(59454 * time.Millisecond)
	for i, ms := range []int64{2400, 0, 300} {
		emit(events.Event{Kind: events.KindStepEnd, Level: events.LevelInfo, StepID: steps[i].id, StepName: steps[i].name,
			StepIndex: i + 1, TS: runEnd, DurationMS: ms})
	}
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400,
	}); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if err := f.e.closeBus(); err != nil {
		t.Fatal(err)
	}

	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", j.ID))
	if rec.Code != 200 {
		t.Fatalf("job detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail jobDetailJSON
	decodeInto(t, rec, &detail)
	if len(detail.Steps) != 3 {
		t.Fatalf("steps = %+v; want the run's three", detail.Steps)
	}
	for i, want := range []int64{2400, 0, 300} {
		got := detail.Steps[i]
		if got.DurationMs == nil || *got.DurationMs != want {
			t.Errorf("step %d (%s) = %v ms; want its own %d, not the job's 59454", i+1, got.Name, got.DurationMs, want)
		}
	}
}

// A run that kept the original at the source check began no step, so it ends none: the steps read "Skipped",
// not "Done" as though they had worked. The one that decided it had nothing to do still reads "Nothing to do".
func TestAStepThatHadNothingToDoReadsNothingWhenNoStepBegan(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	emit := emitStepEvents(t, f, j)
	steps := []struct{ id, name, port string }{{"video", "Video", "work"}, {"audio", "Audio", "nothing"}, {"save", "Save", "work"}}
	for i, s := range steps {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name)})
		emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Port: s.port, Message: s.name + "'s part"})
	}
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictDone, Outcome: "bigger_kept", Reason: "source.damaged",
	}); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if err := f.e.closeBus(); err != nil {
		t.Fatal(err)
	}

	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", j.ID))
	if rec.Code != 200 {
		t.Fatalf("job detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail jobDetailJSON
	decodeInto(t, rec, &detail)
	if len(detail.Steps) != 3 {
		t.Fatalf("steps = %+v; want the run's three", detail.Steps)
	}
	for i, want := range []string{"skipped", "nothing", "skipped"} {
		if got := detail.Steps[i].Outcome; got != want {
			t.Errorf("step %d (%s) = %q; want %q", i+1, detail.Steps[i].Name, got, want)
		}
	}
}

// A running job's step is the one the run is working in. Every step_start (and its decision and note lines) is
// written when the plan is made, so the newest of them is Save whatever the run is doing; the Jobs list read
// "Save · step 3 of 3" while only Video encoded.
func TestTheJobsListNamesTheStepTheRunIsWorkingIn(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	emit := emitStepEvents(t, f, j)
	base := time.Unix(1000, 0)
	steps := []struct{ id, name, port string }{{"video", "Video", "work"}, {"audio", "Audio", "nothing"}, {"save", "Save", "work"}}
	for i, s := range steps {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
		emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Port: s.port, Message: s.name + "'s part", TS: base})
	}
	// A plan note under the last step, written before anything works: it cannot say where the run is.
	emit(events.Event{Kind: events.KindNote, Level: events.LevelInfo, StepID: "save", StepName: "Save",
		StepIndex: 3, Message: "The new file gets the original's name", TS: base})
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	// Nothing has worked yet: the step that will do the work is the first one with work to do.
	if ref := latestStepOf(ctx, f.e.bus, f.e.flows, *j); ref == nil || ref.Name != "Video" || ref.Index != 1 {
		t.Errorf("step before work = %+v; want Video, the first step with work to do", ref)
	}
	emit(events.Event{Kind: events.KindCommand, Level: events.LevelInfo, StepID: "video", StepName: "Video",
		StepIndex: 1, Message: "ffmpeg -i one.mkv", TS: base.Add(1 * time.Second)})
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if ref := latestStepOf(ctx, f.e.bus, f.e.flows, *j); ref == nil || ref.Name != "Video" || ref.Index != 1 {
		t.Errorf("step while Video works = %+v; want Video, not the last planned step", ref)
	}
	emit(events.Event{Kind: events.KindSize, Level: events.LevelInfo, StepID: "save", StepName: "Save",
		StepIndex: 3, Message: "1000 B → 400 B", TS: base.Add(2 * time.Second)})
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if ref := latestStepOf(ctx, f.e.bus, f.e.flows, *j); ref == nil || ref.Name != "Save" || ref.Index != 3 {
		t.Errorf("step while Save works = %+v; want Save, the newest working line's step", ref)
	}
}

// A running job's steps are the ones that have begun. Every step_start is written when the plan is made,
// so Audio and Save read "running" while only Video encoded; the page must not show them at all yet.
func TestARunningJobShowsOnlyTheStepItIsIn(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	emit := emitStepEvents(t, f, j)
	base := time.Unix(1000, 0)
	for i, s := range []struct{ id, name, port string }{{"video", "Video", "work"}, {"audio", "Audio", "nothing"}, {"save", "Save", "work"}} {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
		emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Port: s.port, Message: s.name + "'s part", TS: base})
	}
	emit(events.Event{Kind: events.KindCommand, Level: events.LevelInfo, StepID: "video", StepName: "Video",
		StepIndex: 1, Message: "ffmpeg -i one.mkv", TS: base.Add(1 * time.Second)})
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}

	var detail jobDetailJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", j.ID)), &detail)
	if len(detail.Steps) != 1 {
		t.Fatalf("steps = %+v; want only the step that has begun", detail.Steps)
	}
	if got := detail.Steps[0]; got.Name != "Video" || got.Outcome != "running" {
		t.Errorf("step = %+v; want Video running", got)
	}
	if ref := latestStepOf(ctx, f.e.bus, f.e.flows, *j); ref == nil || ref.Name != "Video" || ref.Index != 1 {
		t.Errorf("list step = %+v; want Video", ref)
	}
}

// The job log can be read for one attempt: a retried job's attempt 2 log must not carry attempt 1's
// lines and step ends. Without the parameter the whole log stays as it is.
func TestTheJobLogCanBeReadForOneAttempt(t *testing.T) {
	f := newJobsFixture(t)
	bus := f.e.bus
	emit := func(e events.Event) {
		t.Helper()
		if err := bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindRunStart, Level: events.LevelInfo, Message: "first attempt"})
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindStepEnd, Level: events.LevelError, StepIndex: 1, StepName: "Video", Message: "first step end"})

	ctx := context.Background()
	if err := f.q.Retry(ctx, f.failed, 0); err != nil {
		t.Fatalf("retry: %v", err)
	}
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.failed || j.Attempt != 2 {
		t.Fatalf("claim after retry = %+v, %v; want attempt 2", j, err)
	}
	emit(events.Event{JobID: f.failed, Attempt: 2, Kind: events.KindRunStart, Level: events.LevelInfo, Message: "second attempt"})
	if err := bus.WaitJob(ctx, f.failed); err != nil {
		t.Fatal(err)
	}

	one := func(path string) []string {
		var lines []logEventJSON
		rec := f.get(path)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		decodeInto(t, rec, &lines)
		var out []string
		for _, l := range lines {
			out = append(out, l.Message)
		}
		return out
	}
	only := one(fmt.Sprintf("/api/v2/jobs/%d/events?attempt=2", f.failed))
	for _, msg := range only {
		if strings.HasPrefix(msg, "first ") {
			t.Errorf("attempt 2's log carries %q from attempt 1", msg)
		}
	}
	if !contains(only, "second attempt") {
		t.Errorf("attempt 2's log = %q; want its run start", only)
	}
	all := one(fmt.Sprintf("/api/v2/jobs/%d/events", f.failed))
	if !contains(all, "first attempt") || !contains(all, "second attempt") {
		t.Errorf("the whole log = %q; want both attempts without the parameter", all)
	}
	if rec := f.get(fmt.Sprintf("/api/v2/jobs/%d/events?attempt=0", f.failed)); rec.Code != 400 {
		t.Errorf("attempt=0 = %d; want 400", rec.Code)
	}
}

// The job's failed line is the History's copy of the run's own end. The processing log says the failure
// once, in the run's end stamped with the failed step (#1005), so the events route leaves the job's
// failed line out and History keeps it.
func TestTheJobLogSaysAFailureOnce(t *testing.T) {
	f := newJobsFixture(t)
	emit := func(e events.Event) {
		t.Helper()
		if err := f.e.bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindRunEnd, Level: events.LevelError,
		Message: "run ffmpeg: ffmpeg exited with code 255: Conversion failed!"})
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindFailed, Level: events.LevelError, Source: "jobs",
		Message: "The video encoder stopped unexpectedly (ffmpeg exit 255)."})
	if err := f.e.bus.WaitJob(context.Background(), f.failed); err != nil {
		t.Fatal(err)
	}

	var lines []logEventJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/events", f.failed)), &lines)
	var messages []string
	for _, l := range lines {
		messages = append(messages, l.Message)
	}
	if contains(messages, "The video encoder stopped unexpectedly (ffmpeg exit 255).") {
		t.Errorf("the log repeats the job's failed line: %q", messages)
	}
	if !contains(messages, "run ffmpeg: ffmpeg exited with code 255: Conversion failed!") {
		t.Errorf("the log = %q; want the run's own end", messages)
	}

	var hist []historyJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/history", f.failed)), &hist)
	var texts []string
	for _, h := range hist {
		texts = append(texts, h.Text)
	}
	if !contains(texts, "The video encoder stopped unexpectedly (ffmpeg exit 255).") {
		t.Errorf("history = %q; want the job's failed line kept there", texts)
	}
}

// The step a running job is in comes from its current attempt. An earlier attempt that failed in Save
// leaves a working line under Save; attempt 2's plan alone must not read as Save running.
func TestTheRunningStepReadsTheCurrentAttemptOnly(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	emit := func(e events.Event) {
		t.Helper()
		if err := f.e.bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindStepStart, Level: events.LevelInfo,
		StepID: "video", StepName: "Video", StepIndex: 1})
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindError, Level: events.LevelError,
		StepID: "save", StepName: "Save", StepIndex: 3, Message: "run ffmpeg: signal: killed"})

	if err := f.q.Retry(ctx, f.failed, 0); err != nil {
		t.Fatalf("retry: %v", err)
	}
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.failed || j.Attempt != 2 {
		t.Fatalf("claim after retry = %+v, %v; want attempt 2", j, err)
	}
	base := time.Unix(2000, 0)
	for i, s := range []struct{ id, name, port string }{{"video", "Video", "work"}, {"audio", "Audio", "nothing"}, {"save", "Save", "work"}} {
		emit(events.Event{JobID: j.ID, Attempt: 2, Kind: events.KindStepStart, Level: events.LevelInfo,
			StepID: s.id, StepName: s.name, StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
		emit(events.Event{JobID: j.ID, Attempt: 2, Kind: events.KindDecision, Level: events.LevelInfo,
			StepID: s.id, StepName: s.name, StepIndex: i + 1, Port: s.port, Message: s.name + "'s part", TS: base})
	}
	if err := f.e.bus.WaitJob(ctx, f.failed); err != nil {
		t.Fatal(err)
	}

	if ref := latestStepOf(ctx, f.e.bus, f.e.flows, *j); ref == nil || ref.Name != "Video" || ref.Index != 1 {
		t.Errorf("list step = %+v; want Video, the current attempt's first working step", ref)
	}
	var detail jobDetailJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", f.failed)), &detail)
	if len(detail.Steps) != 1 || detail.Steps[0].Name != "Video" || detail.Steps[0].Outcome != "running" {
		t.Errorf("steps = %+v; want only Video running", detail.Steps)
	}
}

// A failure with no run end (a build error, an internal error) keeps the job's failed line in the log:
// it is the only line that says what happened.
func TestAFailureWithNoRunEndKeepsItsLine(t *testing.T) {
	f := newJobsFixture(t)
	if err := f.e.bus.Emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindFailed,
		Level: events.LevelError, Source: "jobs", Message: "The job could not build its run."}); err != nil {
		t.Fatal(err)
	}
	if err := f.e.bus.WaitJob(context.Background(), f.failed); err != nil {
		t.Fatal(err)
	}
	var lines []logEventJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/events", f.failed)), &lines)
	var messages []string
	for _, l := range lines {
		messages = append(messages, l.Message)
	}
	if !contains(messages, "The job could not build its run.") {
		t.Errorf("log = %q; want the job's failed line, the only one it has", messages)
	}
}

// A run end that says nothing (a check kept the original) leaves a blank History row; the tab and the
// .txt must not show a timestamp with no text.
func TestTheHistoryLeavesOutAnEmptyRunEnd(t *testing.T) {
	f := newJobsFixture(t)
	emit := func(e events.Event) {
		t.Helper()
		if err := f.e.bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindRunEnd, Level: events.LevelInfo})
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindDone, Level: events.LevelInfo,
		Message: "Original kept · shorter than the original"})
	if err := f.e.bus.WaitJob(context.Background(), f.failed); err != nil {
		t.Fatal(err)
	}
	var hist []historyJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d/history", f.failed)), &hist)
	var texts []string
	for _, h := range hist {
		texts = append(texts, h.Text)
	}
	if contains(texts, "") {
		t.Errorf("history = %q; want no blank row", texts)
	}
	if !contains(texts, "Original kept · shorter than the original") {
		t.Errorf("history = %q; want the done line kept", texts)
	}
}

// The Job page's History tab and its .txt read the detail endpoint's history, not /history, so the
// detail builder leaves the empty run end out too.
func TestTheJobDetailHistoryLeavesOutAnEmptyRunEnd(t *testing.T) {
	f := newJobsFixture(t)
	emit := func(e events.Event) {
		t.Helper()
		if err := f.e.bus.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindRunEnd, Level: events.LevelInfo})
	emit(events.Event{JobID: f.failed, Attempt: 1, Kind: events.KindDone, Level: events.LevelInfo,
		Message: "Original kept · shorter than the original"})
	if err := f.e.bus.WaitJob(context.Background(), f.failed); err != nil {
		t.Fatal(err)
	}
	var detail jobDetailJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", f.failed)), &detail)
	var texts []string
	for _, h := range detail.History {
		texts = append(texts, h.Text)
	}
	if contains(texts, "") {
		t.Errorf("detail history = %q; want no blank row", texts)
	}
	if !contains(texts, "Original kept · shorter than the original") {
		t.Errorf("detail history = %q; want the done line kept", texts)
	}
}

// A run that failed in Video never began Audio: its plan-time "nothing" (copy the sound as is) is not
// something it did. A step after the failed one is skipped, whatever its decision said.
func TestAStepAfterTheFailedOneIsSkipped(t *testing.T) {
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
	for i, s := range []struct{ id, name, port string }{{"video", "Video", "work"}, {"audio", "Audio", "nothing"}, {"save", "Save", "work"}} {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name)})
		emit(events.Event{Kind: events.KindDecision, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Port: s.port, Message: s.name + "'s part"})
	}
	emit(events.Event{Kind: events.KindStepEnd, Level: events.LevelError, StepID: "video", StepName: "Video",
		StepIndex: 1, Message: "1. Video"})
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictFail, Reason: "encode.failed", FailedStep: "video",
	}); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	if err := f.e.closeBus(); err != nil {
		t.Fatal(err)
	}

	var detail jobDetailJSON
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", j.ID)), &detail)
	for i, want := range []string{"failed", "skipped", "skipped"} {
		if got := detail.Steps[i].Outcome; got != want {
			t.Errorf("step %d (%s) = %q; want %q", i+1, detail.Steps[i].Name, got, want)
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
