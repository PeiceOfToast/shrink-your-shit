// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// A paired machine's lines are the run's own account (review #1003, 2): the job page lays its log out by kind and
// reads its steps from the step events, so a remote job has to read like a run on this machine's own.

// eventsSetup is one claimed job on a paired machine, with the jobs routes mounted so the job page can be read.
func eventsSetup(t *testing.T) (*env, *http.Cookie, joinStateWireJSON, int64) {
	t.Helper()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	e.srv.Jobs(e.queue, e.catalog, e.flows, e.bus, nil)
	e.ready()
	return e, cookie, a, jobID
}

// TestARemoteJobsLogKeepsTheKindsTheWorkerSent: the finish stores each line at the kind and time the run gave it, so
// the page can show a step and its decision instead of two identical notes. What a worker may not write is the
// job's own record: a forged done, queued or failed is stored as a note (review #1003, 2).
func TestARemoteJobsLogKeepsTheKindsTheWorkerSent(t *testing.T) {
	e, cookie, a, jobID := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	base := e.clock.Now().Add(-10 * time.Minute)
	finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "bigger_kept", SizeBefore: 1000, SizeAfter: 1200},
		Events: []remote.Event{
			{TS: base, Level: "info", Kind: "run_start", Message: "Starting one.mkv"},
			{TS: base.Add(time.Second), Level: "info", Kind: "step_start", StepIndex: 0, StepName: "Encode",
				Message: "Encode"},
			{TS: base.Add(2 * time.Second), Level: "info", Kind: "decision", Message: "Converting to HEVC"},
			{TS: base.Add(2 * time.Second), Level: "info", Kind: "step_end", StepIndex: 0, StepName: "Encode",
				Message: "Encode done"},
			{TS: base.Add(3 * time.Second), Level: "warn", Kind: "warning", Message: "The share is slow"},
			// The job's history and outcome are the server's: these are kept as notes, not as the lines they claim.
			{TS: base.Add(4 * time.Second), Level: "info", Kind: "done", Message: "forged done"},
			{TS: base.Add(4 * time.Second), Level: "info", Kind: "queued", Message: "forged queued"},
			{TS: base.Add(4 * time.Second), Level: "error", Kind: "failed", Message: "forged failed"},
		},
	})
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}

	want := map[string]events.Kind{
		"Starting one.mkv":   events.KindRunStart,
		"Encode":             events.KindStepStart,
		"Converting to HEVC": events.KindDecision,
		"Encode done":        events.KindStepEnd,
		"The share is slow":  events.KindWarning,
		"forged done":        events.KindNote,
		"forged queued":      events.KindNote,
		"forged failed":      events.KindNote,
	}
	rows, err := e.db.Read().Query(`SELECT message, kind, source, attempt FROM events WHERE job_id = ? ORDER BY seq`,
		jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]events.Kind{}
	for rows.Next() {
		var msg, kind, source string
		var attempt int
		if err := rows.Scan(&msg, &kind, &source, &attempt); err != nil {
			t.Fatal(err)
		}
		if source != "worker" {
			continue // the app's own lines: picked, run_end, done
		}
		if attempt != c.Job.Attempt {
			t.Errorf("the line %q is on attempt %d; want the claim's %d", msg, attempt, c.Job.Attempt)
		}
		seen[msg] = events.Kind(kind)
	}
	for msg, kind := range want {
		if seen[msg] != kind {
			t.Errorf("the log stores %q as %q; want %q (the log = %v)", msg, seen[msg], kind, seen)
		}
	}

	// The page's log reads the same kinds, at the worker's own time: the layout is the one a local run gets.
	rec := e.do(http.MethodGet, "/api/v2/jobs/"+strconv.FormatInt(jobID, 10)+"/events", "",
		map[string]string{"Cookie": cookie.String()}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job log = %d %s", rec.Code, rec.Body)
	}
	var lines []logEventJSON
	decodeInto(t, rec, &lines)
	byMessage := map[string]logEventJSON{}
	for _, l := range lines {
		byMessage[l.Message] = l
	}
	for msg, kind := range map[string]string{
		"Starting one.mkv":   "run_start",
		"Converting to HEVC": "decision",
		"The share is slow":  "warning",
		"forged done":        "note",
	} {
		if got := byMessage[msg]; got.Kind != kind {
			t.Errorf("the page's log has %q as %q; want %q", msg, got.Kind, kind)
		}
	}
	if got := byMessage["Converting to HEVC"].TS; got != timeJSON2(base.Add(2*time.Second)) {
		t.Errorf("the decision's time = %q; want the worker's own %q", got, timeJSON2(base.Add(2*time.Second)))
	}
	if got := byMessage["Converting to HEVC"].Source; got != "worker" {
		t.Errorf("the decision's source = %q; want the machine's own line", got)
	}
}

// TestARemoteJobsStepsComeFromTheWorkerStepEvents: the job page's steps are paired from the run's step events, at
// the worker's own times, so a finished remote job shows its steps and its Log tab fills instead of saying it never
// started (review #1003, 2).
func TestARemoteJobsStepsComeFromTheWorkerStepEvents(t *testing.T) {
	e, cookie, a, jobID := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	runID, err := strconv.ParseInt(c.Job.ID, 10, 64)
	if err != nil {
		t.Fatalf("job id %q: %v", c.Job.ID, err)
	}
	setRunStartedAt(t, e, runID, stepTimesRecordedFrom.Add(time.Hour))
	t0 := stepTimesRecordedFrom.Add(time.Hour)
	finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: 500},
		Events: []remote.Event{
			// The second step starts first in the log: steps are paired by their index, and listed in start order.
			{TS: t0.Add(40 * time.Second), Kind: "step_start", StepIndex: 1, StepName: "Audio", StepType: "copy"},
			{TS: t0.Add(45 * time.Second), Kind: "step_end", StepIndex: 1, StepName: "Audio", StepType: "copy", DurationMS: 5000},
			{TS: t0, Kind: "step_start", StepIndex: 0, StepName: "Encode", StepType: "encode"},
			// The ends are written together when the run finishes, so each end's time is the run's last moment:
			// the end says how long its own step worked.
			{TS: t0.Add(45 * time.Second), Kind: "step_end", StepIndex: 0, StepName: "Encode", StepType: "encode", DurationMS: 30000},
			// The Audio step decided to do nothing: the page says so instead of calling it done.
			{TS: t0.Add(42 * time.Second), Kind: "decision", StepIndex: 1, StepName: "Audio", Port: "nothing",
				Message: "Copying the sound"},
			{TS: t0.Add(45 * time.Second), Kind: "decision", Message: "Saved one.mkv"},
		},
	})
	// The server stamps a worker's event with the server clock when its time is far from it, so these events read
	// as the shared clock's 2026-11-27 (pre-#1021). Move them past the boundary, as a run of this date would be.
	shiftEventsAfterBoundary(t, e, runID)
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}

	rec := e.do(http.MethodGet, "/api/v2/jobs/"+strconv.FormatInt(jobID, 10), "",
		map[string]string{"Cookie": cookie.String()}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job detail = %d %s", rec.Code, rec.Body)
	}
	var detail jobDetailJSON
	decodeInto(t, rec, &detail)
	if len(detail.Steps) != 2 {
		t.Fatalf("the job's steps = %+v; want the run's two, so the Log tab has steps to lay out", detail.Steps)
	}
	for i, want := range []struct {
		name    string
		outcome string
		ms      int64
	}{
		{"Audio", "nothing", 5000},
		{"Encode", "done", 30000},
	} {
		got := detail.Steps[i]
		if got.Name != want.name || got.Outcome != want.outcome || got.DurationMs == nil || *got.DurationMs != want.ms {
			t.Errorf("step %d = %+v; want %s %s in %d ms from the worker's own times", i, got, want.name, want.outcome, want.ms)
		}
	}
}

// A failed save: the page's steps say Save failed, the steps before it stay done, and the failure names the step by its
// display name ("Save"), not its id.
func TestAFailedSaveShowsSaveFailedAndTheEarlierStepsDone(t *testing.T) {
	e, cookie, a, jobID := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	t0 := stepTimesRecordedFrom.Add(time.Hour)
	finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "fail", Reason: "The new file could not be placed.", FailedStep: "save", Code: "replace.record_unsettled"},
		Events: []remote.Event{
			{TS: t0, Kind: "step_start", StepIndex: 0, StepName: "Encode", StepID: "video", StepType: "encode"},
			{TS: t0.Add(30 * time.Second), Kind: "step_end", Level: "info", StepIndex: 0, StepName: "Encode", StepID: "video", StepType: "encode"},
			{TS: t0.Add(31 * time.Second), Kind: "step_start", StepIndex: 1, StepName: "Save", StepID: "save", StepType: "file.save"},
			{TS: t0.Add(40 * time.Second), Kind: "step_end", Level: "error", Message: "The new file could not be placed.", StepIndex: 1, StepName: "Save", StepID: "save", StepType: "file.save"},
		},
	})
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodGet, "/api/v2/jobs/"+strconv.FormatInt(jobID, 10), "",
		map[string]string{"Cookie": cookie.String()}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job detail = %d %s", rec.Code, rec.Body)
	}
	var detail jobDetailJSON
	decodeInto(t, rec, &detail)
	if len(detail.Steps) != 2 {
		t.Fatalf("steps = %+v, want the two the run had", detail.Steps)
	}
	if detail.Steps[0].Outcome != "done" || detail.Steps[1].Outcome != "failed" {
		t.Errorf("steps = %+v, want Encode done and Save failed", detail.Steps)
	}
	if detail.Failure == nil || detail.Failure.Step != "Save" {
		t.Errorf("failure = %+v, want the failed step named by its display name, Save", detail.Failure)
	}
}

// TestARemoteJobsMediaTableMatchesALocalOnes: a machine's probe lines carry the side and file summary a local run's
// do, and the server keeps them, so the job page's Before and after table reads the same for a remote job as for one
// run here. The wire half (a probe line keeping its data across JSON) is TestAProbeLinesDataCrossesTheWire in
// internal/remote.
func TestARemoteJobsMediaTableMatchesALocalOnes(t *testing.T) {
	f := newJobsFixture(t)
	emitProbe(t, f, f.done, 1, "before", beforeMediaProbe())
	emitProbe(t, f, f.done, 1, "after", afterMediaProbe())
	local := mediaDetail(t, f, f.done).Media
	if len(local) == 0 {
		t.Fatal("the local job has no table; there is nothing to compare")
	}

	e, cookie, a, jobID := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400},
		Events: []remote.Event{
			{Level: "info", Kind: "probe", Message: "H.264, AC-3",
				Data: map[string]any{"side": "before", "tracks": media.Summarize(beforeMediaProbe())}},
			{Level: "info", Kind: "probe", Message: "HEVC, AC-3",
				Data: map[string]any{"side": "after", "tracks": media.Summarize(afterMediaProbe())}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodGet, "/api/v2/jobs/"+strconv.FormatInt(jobID, 10), "",
		map[string]string{"Cookie": cookie.String()}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job detail = %d %s", rec.Code, rec.Body)
	}
	var d jobDetailJSON
	decodeInto(t, rec, &d)
	if !reflect.DeepEqual(d.Media, local) {
		t.Fatalf("the remote job's media =\n%#v\nwant the local job's\n%#v", d.Media, local)
	}
}

// TestARemoteLineThatIsNotAProbeKeepsNoData: a probe's data is the only data the server needs, for the job page's
// Before and after table. A line of any other kind posted with data is stored without it: the worker's own data stays
// on its machine.
func TestARemoteLineThatIsNotAProbeKeepsNoData(t *testing.T) {
	e, _, a, jobID := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400},
		Events: []remote.Event{
			{Level: "info", Kind: "probe", Message: "H.264, AC-3",
				Data: map[string]any{"side": "before", "tracks": media.Summarize(beforeMediaProbe())}},
			{Level: "info", Kind: "note", Message: "a note carrying data",
				Data: map[string]any{"kept": "on the worker"}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}
	rows, err := e.db.Read().Query(`SELECT kind, data FROM events WHERE job_id = ? AND source = 'worker'`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	data := map[string]string{}
	for rows.Next() {
		var kind, d string
		if err := rows.Scan(&kind, &d); err != nil {
			t.Fatal(err)
		}
		data[kind] = d
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if probe := data["probe"]; probe == "" {
		t.Fatal("the probe line was stored without its data; the table is built from it")
	}
	if note := data["note"]; note != "" {
		t.Fatalf("a note was stored with data %q; only a probe's data is kept", note)
	}
}
