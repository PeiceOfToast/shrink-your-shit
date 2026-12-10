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
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	setRunStartedAt(t, f.e, j.ID, started)
	emit := emitStepEvents(t, f, j)
	base := time.Unix(1000, 0)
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
