// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// stepDurationsOfRunStartedAt runs one job whose three steps each report their own time (2400, 0, 300 ms), sets
// when its run started, and returns the durations the job detail shows for the three steps.
func stepDurationsOfRunStartedAt(t *testing.T, started time.Time) []*int64 {
	t.Helper()
	return stepDurationsOfRun(t, started, started)
}

// stepDurationsOfRun is stepDurationsOfRunStartedAt with the attempt's events at their own time, which may differ from
// the run start (a late-arriving event is stamped when it arrives).
func stepDurationsOfRun(t *testing.T, started, eventsAt time.Time) []*int64 {
	t.Helper()
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	setRunStartedAt(t, f.e, j.ID, started)
	emit := emitStepEvents(t, f, j)
	// The attempt's events happen at the run start, so the start and the events agree.
	base := eventsAt
	steps := []struct{ id, name string }{{"video", "Video"}, {"audio", "Audio"}, {"save", "Save"}}
	for i, s := range steps {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
	}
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
		t.Fatalf("steps = %+v; want three", detail.Steps)
	}
	out := make([]*int64, 0, 3)
	for _, st := range detail.Steps {
		out = append(out, st.DurationMs)
	}
	return out
}

// setRunStartedAt sets when a job's run started. The shared test clock starts before #1021, so a run claimed under it
// reads as an old run; a test about new runs sets its run start itself, and the clock stays as it is.
func setRunStartedAt(t *testing.T, e *env, jobID int64, started time.Time) {
	t.Helper()
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET started_at = ? WHERE id = ?`, started.UnixMilli(), jobID)
		return err
	}); err != nil {
		t.Fatalf("set the run start: %v", err)
	}
}

// A run that started before #1021 wrote a plan-time figure, not the step's time: its steps show no time.
func TestAPreFix1021RunShowsNoStepTime(t *testing.T) {
	got := stepDurationsOfRunStartedAt(t, stepTimesRecordedFrom.Add(-time.Minute))
	for i, d := range got {
		if d != nil {
			t.Errorf("step %d of a run started before #1021 = %d ms; want no time recorded (null)", i+1, *d)
		}
	}
}

// A run that started exactly at the boundary is a new-style run: its steps keep their own times.
func TestARunAtTheBoundaryShowsItsStepTimes(t *testing.T) {
	assertOwnStepTimes(t, stepDurationsOfRunStartedAt(t, stepTimesRecordedFrom))
}

// A run that started after #1021 keeps its steps' own times, as before.
func TestANewRunShowsItsStepTimes(t *testing.T) {
	assertOwnStepTimes(t, stepDurationsOfRunStartedAt(t, stepTimesRecordedFrom.Add(time.Hour)))
}

func assertOwnStepTimes(t *testing.T, got []*int64) {
	t.Helper()
	for i, want := range []int64{2400, 0, 300} {
		if got[i] == nil || *got[i] != want {
			t.Errorf("step %d = %v; want its own %d ms", i+1, got[i], want)
		}
	}
}

// shiftEventsAfterBoundary moves one job's stored events 14 days later. The shared test clock starts 2026-11-27, so
// the events a test emits read as pre-#1021; a test about new runs moves its own events past the boundary. The step
// durations asserted do not depend on event times; only the rule reads them.
func shiftEventsAfterBoundary(t *testing.T, e *env, jobID int64) {
	t.Helper()
	// Emit queues the write; wait until the job's events are in the database before moving them.
	if err := e.bus.WaitJob(context.Background(), jobID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE events SET ts = ts + ? WHERE job_id = ?`, (14 * 24 * time.Hour).Milliseconds(), jobID)
		return err
	}); err != nil {
		t.Fatalf("move the events: %v", err)
	}
}

// stepDurationsAfterRequeue runs one job whose steps report their own times (2400, 0, 300 ms) on the shared clock, which
// starts before #1021, then requeues it. A requeue clears the run start but keeps the attempt, so the steps shown are
// still that attempt's. movedPastBoundary moves the attempt's events past the boundary first.
func stepDurationsAfterRequeue(t *testing.T, movedPastBoundary bool) []*int64 {
	t.Helper()
	return stepDurationsAfterRequeueAt(t, movedPastBoundary, movedPastBoundary)
}

// stepDurationsAfterRequeueAt is stepDurationsAfterRequeue with the events and the attempt moved separately: the events
// may be post-date while the attempt (its own start) is pre-date.
func stepDurationsAfterRequeueAt(t *testing.T, movedEvents, movedAttempt bool) []*int64 {
	t.Helper()
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	emit := emitStepEvents(t, f, j)
	base := f.e.clock.Now()
	steps := []struct{ id, name string }{{"video", "Video"}, {"audio", "Audio"}, {"save", "Save"}}
	for i, s := range steps {
		emit(events.Event{Kind: events.KindStepStart, Level: events.LevelInfo, StepID: s.id, StepName: s.name,
			StepIndex: i + 1, Message: fmt.Sprintf("%d. %s", i+1, s.name), TS: base})
	}
	for i, ms := range []int64{2400, 0, 300} {
		emit(events.Event{Kind: events.KindStepEnd, Level: events.LevelInfo, StepID: steps[i].id, StepName: steps[i].name,
			StepIndex: i + 1, TS: base.Add(time.Minute), DurationMS: ms})
	}
	if err := f.e.bus.WaitJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if movedEvents {
		shiftEventsAfterBoundary(t, f.e, j.ID)
	}
	if movedAttempt {
		shiftAttemptAfterBoundary(t, f.e, j.ID)
	}
	if err := f.q.Requeue(ctx, j.ID, "lease lost"); err != nil {
		t.Fatalf("requeue: %v", err)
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
		t.Fatalf("steps = %+v; want three", detail.Steps)
	}
	out := make([]*int64, 0, 3)
	for _, st := range detail.Steps {
		out = append(out, st.DurationMs)
	}
	return out
}

// A requeued run whose events are before the boundary is an old run: its steps show no time, not the ~0 s the requeue
// would leave if the cleared run start decided.
func TestARequeuedPreDateRunShowsNoStepTime(t *testing.T) {
	for i, got := range stepDurationsAfterRequeue(t, false) {
		if got != nil {
			t.Errorf("step %d = %d ms; want no time for a requeued pre-#1021 run", i+1, *got)
		}
	}
}

// A requeued run whose events are past the boundary keeps its own step times: the requeue cleared only the run start.
func TestARequeuedPostDateRunKeepsItsStepTimes(t *testing.T) {
	assertOwnStepTimes(t, stepDurationsAfterRequeue(t, true))
}

// The rule with no event time and no run start: a job never claimed has no run to date, so its steps keep their times;
// an event time or a run start decides otherwise.
func TestStepTimesRecordedDecidesWithoutEventTimeOrRunStart(t *testing.T) {
	pre := stepTimesRecordedFrom.Add(-time.Hour)
	post := stepTimesRecordedFrom.Add(time.Hour)
	cases := []struct {
		name    string
		evs     []events.Event
		started *time.Time
		want    bool
	}{
		{"no events, no start: keeps its times", nil, nil, true},
		{"no events, pre-date start: old", nil, &pre, false},
		{"no events, post-date start: timed", nil, &post, true},
		{"pre-date event beats a post-date start", []events.Event{{TS: pre}}, &post, false},
		{"a pre-date start makes a run old even with post-date events", []events.Event{{TS: post}}, &pre, false},
		{"post-date events with no start are new", []events.Event{{TS: post}}, nil, true},
		{"untimed events fall back to the start", []events.Event{{}}, &pre, false},
	}
	for _, c := range cases {
		if got := stepTimesRecorded(c.evs, c.started); got != c.want {
			t.Errorf("%s: stepTimesRecorded = %v; want %v", c.name, got, c.want)
		}
	}
}

// A run that started before the boundary is old even when its events arrive after it: the start decides as well as the
// events, so a late event cannot make an old run read as new (#1100 r2).
func TestAPreDateRunWithLateEventsShowsNoStepTime(t *testing.T) {
	for i, got := range stepDurationsOfRun(t, stepTimesRecordedFrom.Add(-time.Hour), stepTimesRecordedFrom.Add(time.Hour)) {
		if got != nil {
			t.Errorf("step %d = %d ms; want no time for a run that started before #1021", i+1, *got)
		}
	}
}

// shiftAttemptAfterBoundary moves one job's attempt start 14 days later, past the boundary (see shiftEventsAfterBoundary).
func shiftAttemptAfterBoundary(t *testing.T, e *env, jobID int64) {
	t.Helper()
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE job_attempts SET started_at = started_at + ? WHERE job_id = ?`,
			(14 * 24 * time.Hour).Milliseconds(), jobID)
		return err
	}); err != nil {
		t.Fatalf("move the attempt's start: %v", err)
	}
}

// A requeued run whose events are post-date but whose attempt started before the boundary is an old run: the attempt's
// own start decides once the job has no run start (#1100 r3).
func TestARequeuedPreDateAttemptWithLateEventsShowsNoStepTime(t *testing.T) {
	for i, got := range stepDurationsAfterRequeueAt(t, true, false) {
		if got != nil {
			t.Errorf("step %d = %d ms; want no time for a requeued run whose attempt started pre-#1021", i+1, *got)
		}
	}
}
