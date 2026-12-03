// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	encode "github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// fakeCards is the hardware detector's last pass, set before ready(). TestRun answers run, and after (when set) is
// what a finished run leaves behind, so a test can show the page reading the new result.
type fakeCards struct {
	ans    hw.Answer
	ok     bool
	run    string     // TestRun's answer; "" is a pass already going with no id to give
	after  *hw.Answer // what Current serves once the test has run
	tested []string   // the workers TestRun was asked about
	test   hw.TestState
	has    bool // a run the person asked for exists
}

func (f *fakeCards) Current() (hw.Answer, bool) { return f.ans, f.ok }

func (f *fakeCards) Test() (hw.TestState, bool) { return f.test, f.has }

func (f *fakeCards) TestRun(workerID string) string {
	f.tested = append(f.tested, workerID)
	if f.run != "" {
		f.test, f.has = hw.TestState{RunID: f.run, Running: true}, true
	}
	if f.after != nil {
		f.ans, f.ok = *f.after, true
	}
	return f.run
}

// qsvCards is one working HEVC encoder and one whose test failed, on an Intel card.
func qsvCards() *fakeCards {
	device := "/dev/dri/renderD128"
	hevc := hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: device}
	h264 := hw.Candidate{Encoder: "h264_qsv", Family: encode.FamilyQSV, Codec: "h264", Device: device}
	return &fakeCards{ok: true, run: "1", ans: hw.Answer{
		Inventory: hw.Inventory{Verdicts: []hw.Verdict{
			{Candidate: hevc, Available: true},
			{Candidate: h264, Available: false, Reason: "the encoder stopped"},
		}},
		Devices: []hw.DeviceRecord{{Candidate: hevc, Decode: true, Scale: true}},
	}}
}

// failingCards is qsvCards after a pass whose HEVC test failed, so its family is listed but takes no jobs.
func failingCards() *fakeCards {
	c := qsvCards()
	c.ans.Inventory.Verdicts[0].Available = false
	c.ans.Inventory.Verdicts[0].Reason = "the encoder stopped"
	return c
}

// familyOf is one entry of the read array by family name, or a failure when it is not listed.
func familyOf(t *testing.T, list []workerEncoderJSON, family string) workerEncoderJSON {
	t.Helper()
	for _, e := range list {
		if e.Family == family {
			return e
		}
	}
	t.Fatalf("families = %+v; want %q listed", list, family)
	return workerEncoderJSON{}
}

func (e *env) getWorkerJSON(t *testing.T, cookie *http.Cookie, path string, v any) {
	t.Helper()
	rec := e.do(http.MethodGet, path, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s; want 200", path, rec.Code, rec.Body)
	}
	decodeInto(t, rec, v)
}

func (e *env) patchWorker(t *testing.T, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(http.MethodPatch, "/api/v2/workers/local", body, write(withSession(cookie)), false)
}

func TestWorkersListShowsThisComputer(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	var list []workerJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	if len(list) != 1 {
		t.Fatalf("workers = %d rows; want the built-in one", len(list))
	}
	got := list[0]
	if got.ID != "local" || got.Name != "This computer" || !got.Local || got.Address != "" {
		t.Errorf("worker = %+v; want this computer, local, no address", got)
	}
	if got.State != "idle" || len(got.Now) != 0 || got.DoneToday != 0 {
		t.Errorf("state = %q now = %+v doneToday = %d; want idle, nothing running, none done", got.State, got.Now, got.DoneToday)
	}
	// No detection pass yet: the processor is the only family, and it has the worker's files at once.
	if got.Slots != 1 {
		t.Errorf("slots = %d; want the one processor slot", got.Slots)
	}
	if len(got.Encoders) != 1 || got.Encoders[0].Family != "cpu" || got.Encoders[0].Slots != 1 || got.Encoders[0].Status != "ok" {
		t.Errorf("encoders = %+v; want the processor with one slot", got.Encoders)
	}
	if cpu := got.Encoders[0]; cpu.Device != nil || cpu.Reason != nil || len(cpu.Codecs) != 3 || !cpu.Codecs[0].OK {
		t.Errorf("processor = %+v; want no card or reason, three working codecs", cpu)
	}
	if got.GPU != nil {
		t.Errorf("gpu = %+v; want no card before a detection pass", got.GPU)
	}

	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	if detail.Hours != nil {
		t.Errorf("hours = %+v; want any time", detail.Hours)
	}
	if len(detail.Encoders) != 1 || detail.Encoders[0].Family != "cpu" || detail.Libraries == nil || detail.NewLibraries == nil {
		t.Errorf("encoders = %+v libraries = %v newLibraries = %v; want the processor and empty lists", detail.Encoders, detail.Libraries, detail.NewLibraries)
	}

	rec := e.do(http.MethodGet, "/api/v2/workers/nope", "", withSession(cookie), false)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "worker_not_found" {
		t.Errorf("unknown worker = %d %s; want 404 worker_not_found", rec.Code, code)
	}
}

func TestWorkerSettingsArePatchedAndStored(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	for { // the page's wake is what is checked below; earlier handlers may have left one
		select {
		case <-e.scans.wakes:
			continue
		default:
		}
		break
	}

	rec := e.patchWorker(t, cookie, `{"encoders":[{"family":"cpu","slots":3}],"hours":{"from":"22:00","to":"06:00"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s; want 200", rec.Code, rec.Body)
	}
	var detail workerDetailJSON
	decodeInto(t, rec, &detail)
	if detail.Slots != 3 || familyOf(t, detail.Encoders, "cpu").Slots != 3 {
		t.Errorf("slots = %d encoders = %+v; want three processor slots", detail.Slots, detail.Encoders)
	}
	if detail.Hours == nil || detail.Hours.From != "22:00" || detail.Hours.To != "06:00" {
		t.Errorf("hours = %+v; want 22:00 to 06:00", detail.Hours)
	}

	// Stored: a second look, through the store rather than the handler's copy, sees the same settings.
	wk, err := workers.Open(e.db).Get(context.Background(), workers.LocalID)
	if err != nil {
		t.Fatal(err)
	}
	if len(wk.Encoders.Custom) != 1 || wk.Encoders.Custom[0] != (workers.Encoder{Family: "cpu", Slots: 3}) ||
		wk.Hours == nil || wk.Hours.From != "22:00" || wk.Hours.To != "06:00" {
		t.Errorf("stored = %+v; want three processor slots, 22:00 to 06:00", wk)
	}
	select {
	case <-e.scans.wakes:
	case <-time.After(2 * time.Second):
		t.Fatal("saving the settings did not wake the worker")
	}

	// null clears the hours: the worker takes jobs at any time again.
	rec = e.patchWorker(t, cookie, `{"hours":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH hours null = %d %s; want 200", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &detail)
	if detail.Hours != nil {
		t.Errorf("hours = %+v after null; want any time", detail.Hours)
	}
}

func TestWorkerPatchRefusesWhatThePageCannotTake(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	cases := []struct {
		name, body, code, field string
		status                  int
	}{
		{"files at once", `{"slots":3}`, "invalid_setting", "slots", http.StatusBadRequest},
		{"graphics slots", `{"gpuSlots":0}`, "invalid_setting", "encoders", http.StatusBadRequest},
		{"primary encoder", `{"primaryEncoder":"cpu"}`, "invalid_setting", "encoders", http.StatusBadRequest},
		{"equal hours", `{"hours":{"from":"09:00","to":"09:00"}}`, "invalid_setting", "hours", http.StatusBadRequest},
		{"hours missing a digit", `{"hours":{"from":"9:00","to":"06:00"}}`, "invalid_setting", "hours", http.StatusBadRequest},
		{"libraries on this computer", `{"libraries":[]}`, "local_worker", "", http.StatusConflict},
		{"unknown family", `{"encoders":[{"family":"h264_qsv","slots":1}]}`, "invalid_encoder", "encoders[0].family", http.StatusBadRequest},
		{"missing family", `{"encoders":[]}`, "invalid_setting", "encoders", http.StatusBadRequest},
		{"duplicate family", `{"encoders":[{"family":"cpu","slots":1},{"family":"cpu","slots":0}]}`, "invalid_setting", "encoders", http.StatusBadRequest},
		{"too many slots", `{"encoders":[{"family":"cpu","slots":17}]}`, "invalid_setting", "encoders[0].slots", http.StatusBadRequest},
		{"negative slots", `{"encoders":[{"family":"cpu","slots":-1}]}`, "invalid_setting", "encoders[0].slots", http.StatusBadRequest},
	}
	for _, c := range cases {
		rec := e.patchWorker(t, cookie, c.body)
		code, _, env := errorBody(t, rec)
		// An error on no one field leaves field out of the envelope entirely.
		wantField := any(c.field)
		if c.field == "" {
			wantField = nil
		}
		if rec.Code != c.status || code != c.code || env["field"] != wantField {
			t.Errorf("%s = %d %q field %v; want %d %q field %q\n%s", c.name, rec.Code, code, env["field"], c.status, c.code, c.field, rec.Body)
		}
	}

	// A refused change stores nothing: the settings from before the refusals are still the ones stored.
	wk, err := workers.Open(e.db).Get(context.Background(), workers.LocalID)
	if err != nil {
		t.Fatal(err)
	}
	if wk.Encoders.Custom != nil || wk.Encoders.Legacy != nil ||
		wk.Hours != nil || wk.Slots != 1 {
		t.Errorf("stored = %+v after refusals; want the new-worker defaults, as before the refusals", wk)
	}
}

func TestWorkerShowsTheCardTheDetectorFound(t *testing.T) {
	e := newEnv(t, false)
	e.cards = qsvCards()
	e.ready()
	cookie := e.setup()

	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	if detail.GPU == nil || detail.GPU.Name != "Intel Quick Sync (hevc_qsv)" || detail.GPU.Family != "qsv" {
		t.Errorf("gpu = %+v; want the Intel card on hevc_qsv", detail.GPU)
	}
	qsv := familyOf(t, detail.Encoders, "qsv")
	if qsv.Label != "Intel Quick Sync" || qsv.Status != "ok" || qsv.Slots != 1 || qsv.Device == nil || *qsv.Device != "/dev/dri/renderD128" {
		t.Errorf("qsv family = %+v; want the working card with the upgrade's graphics slot", qsv)
	}
	if len(qsv.Codecs) != 2 || qsv.Codecs[0] != (workerCodecJSON{Name: "hevc_qsv", OK: true}) || qsv.Codecs[1] != (workerCodecJSON{Name: "h264_qsv", OK: false}) {
		t.Errorf("qsv codecs = %+v; want hevc_qsv working and h264_qsv not", qsv.Codecs)
	}
	if cpu := familyOf(t, detail.Encoders, "cpu"); cpu.Slots != 0 || cpu.Device != nil {
		t.Errorf("cpu family = %+v; want no processor slots while the card has one", cpu)
	}

	// The order is the preference: the processor first takes its slots from the card.
	rec := e.patchWorker(t, cookie, `{"encoders":[{"family":"cpu","slots":1},{"family":"qsv","slots":0}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put the processor first = %d %s; want 200", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &detail)
	if len(detail.Encoders) != 2 || detail.Encoders[0].Family != "cpu" || detail.GPU != nil {
		t.Errorf("encoders = %+v gpu = %+v; want the processor first and no card in use", detail.Encoders, detail.GPU)
	}

	rec = e.patchWorker(t, cookie, `{"encoders":[{"family":"qsv","slots":2},{"family":"cpu","slots":0}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("give the card two slots = %d %s; want 200", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &detail)
	if detail.Slots != 2 || detail.Encoders[0].Family != "qsv" || detail.Encoders[0].Slots != 2 || detail.GPU == nil {
		t.Errorf("encoders = %+v gpu = %+v; want qsv first with two slots", detail.Encoders, detail.GPU)
	}

	rec = e.patchWorker(t, cookie, `{"encoders":[{"family":"nvenc","slots":1},{"family":"qsv","slots":1},{"family":"cpu","slots":0}]}`)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_encoder" {
		t.Errorf("unknown family = %d %q; want 400 invalid_encoder", rec.Code, code)
	}
}

// A family whose test failed is listed with its reason, and asking for slots on it is refused: the scheduler would
// never give it a job.
func TestFailingFamilyTakesNoSlots(t *testing.T) {
	e := newEnv(t, false)
	e.cards = failingCards()
	e.ready()
	cookie := e.setup()

	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	qsv := familyOf(t, detail.Encoders, "qsv")
	if qsv.Status != "failing" || qsv.Reason == nil || *qsv.Reason != "the encoder stopped" || qsv.Slots != 0 {
		t.Errorf("qsv family = %+v; want the failed test's reason and no slots", qsv)
	}
	if detail.GPU != nil {
		t.Errorf("gpu = %+v; want no card in use", detail.GPU)
	}
	if cpu := familyOf(t, detail.Encoders, "cpu"); cpu.Slots != 1 {
		t.Errorf("cpu family = %+v; want the files at once, since no card works", cpu)
	}

	rec := e.patchWorker(t, cookie, `{"encoders":[{"family":"qsv","slots":1},{"family":"cpu","slots":0}]}`)
	if code, message, _ := errorBody(t, rec); rec.Code != http.StatusConflict || code != "encoder_not_working" ||
		message != "That encoder failed its test. Test the encoders, then try it again." {
		t.Errorf("slots on a failed family = %d %q %q; want 409 encoder_not_working", rec.Code, code, message)
	}

	// The failed family can still be listed off, in the person's order.
	rec = e.patchWorker(t, cookie, `{"encoders":[{"family":"qsv","slots":0},{"family":"cpu","slots":1}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("list the failed family off = %d %s; want 200", rec.Code, rec.Body)
	}
}

// The list tells the page what the worker is doing and how much it finished today, from the queue.
func TestWorkerShowsTheRunningJobAndTodaysWork(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()

	var list []workerJSON
	f.e.getWorkerJSON(t, f.cookie, "/api/v2/workers", &list)
	if len(list) != 1 || list[0].DoneToday != 1 {
		t.Fatalf("workers = %+v; want one row, one job done today", list)
	}
	if list[0].State != "idle" || len(list[0].Now) != 0 {
		t.Errorf("state = %q now = %+v with nothing claimed; want idle", list[0].State, list[0].Now)
	}

	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	var d workerDetailJSON
	f.e.getWorkerJSON(t, f.cookie, "/api/v2/workers/local", &d)
	if d.State != "converting" || len(d.Now) != 1 {
		t.Fatalf("state = %q now = %+v while converting; want the running job", d.State, d.Now)
	}
	if d.Now[0].JobID != fmt.Sprint(j.ID) || d.Now[0].File != "one.mkv" || d.Now[0].Step != nil {
		t.Errorf("now = %+v; want job %d on one.mkv with no step started yet", d.Now, j.ID)
	}

	// The last step the job started is the one the page names, with the workflow's step count.
	if err := f.e.bus.Emit(events.Event{JobID: j.ID, Attempt: j.Attempt, Kind: events.KindStepStart, Level: events.LevelInfo,
		StepIndex: 1, StepName: "Video", Message: "1. Video"}); err != nil {
		t.Fatal(err)
	}
	step := latestStepOf(ctx, f.e.bus, f.e.flows, *j)
	deadline := time.Now().Add(3 * time.Second)
	for step == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		step = latestStepOf(ctx, f.e.bus, f.e.flows, *j)
	}
	if step == nil || step.Name != "Video" || step.Index != 1 || step.Count < 2 {
		t.Errorf("step = %+v; want step 1 of the workflow's Video", step)
	}
	rev, err := f.e.flows.Revision(ctx, j.WorkflowID, j.WorkflowRev)
	if err != nil {
		t.Fatal(err)
	}
	if step.Count != len(rev.Flow.Steps) {
		t.Errorf("step count = %d; want the revision's %d steps", step.Count, len(rev.Flow.Steps))
	}

	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{Verdict: jobs.VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400, OutputPath: j.Path + "-shrunk.mkv"}); err != nil {
		t.Fatal(err)
	}
	f.e.getWorkerJSON(t, f.cookie, "/api/v2/workers", &list)
	if list[0].State != "idle" || len(list[0].Now) != 0 || list[0].DoneToday != 2 {
		t.Errorf("after finishing = %+v; want idle and two done today", list[0])
	}
}

// The Test button (page 10) starts a pass and answers its run id; the results arrive as probe events.
func TestCapabilitiesTestStartsARun(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	cards.run = "7"
	e.cards = cards
	e.ready()
	cookie := e.setup()

	rec := e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("test = %d %s; want 200", rec.Code, rec.Body)
	}
	var got workerTestJSON
	decodeInto(t, rec, &got)
	if got.RunID != "7" {
		t.Errorf("runId = %q, want 7", got.RunID)
	}
	if len(cards.tested) != 1 || cards.tested[0] != workers.LocalID {
		t.Errorf("tested = %v; want one run for the local worker", cards.tested)
	}
}

// After the run, the page reads the run's result: the encoder that now works is offered again.
func TestCapabilitiesTestUpdatesWhatThePageReads(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	hevc := hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	h264 := hw.Candidate{Encoder: "h264_qsv", Family: encode.FamilyQSV, Codec: "h264", Device: "/dev/dri/renderD128"}
	cards.after = &hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{
		{Candidate: hevc, Available: true},
		{Candidate: h264, Available: true},
	}}}
	e.cards = cards
	e.ready()
	cookie := e.setup()

	if rec := e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("test = %d %s; want 200", rec.Code, rec.Body)
	}
	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	qsv := familyOf(t, detail.Encoders, "qsv")
	if len(qsv.Codecs) != 2 || !qsv.Codecs[1].OK {
		t.Errorf("encoders after the run = %+v; want h264_qsv working as the run found it", detail.Encoders)
	}
}

// The worker item says where its latest encoder test stands (page 10): nothing before one has run, then the run's
// id, whether it is still going and when it finished. A page polling for its own run id sees a re-test end even
// when its results are the same as before.
func TestWorkerTestStandingInTheWorkerItem(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	e.cards = cards
	e.ready()
	cookie := e.setup()

	var list []workerJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	if len(list) != 1 || list[0].Test != nil {
		t.Fatalf("before any run = %+v; want no test", list)
	}

	rec := e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false)
	var started workerTestJSON
	decodeInto(t, rec, &started)
	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	if detail.Test == nil || detail.Test.RunID != started.RunID || !detail.Test.Running || detail.Test.FinishedAt != nil {
		t.Fatalf("while running = %+v; want run %q running with no finish time", detail.Test, started.RunID)
	}

	// It ends. A re-test that finds the same thing is a new run, and its end is what the page waits for.
	cards.run = "2"
	rec = e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false)
	decodeInto(t, rec, &started)
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	if detail.Test == nil || detail.Test.RunID != "2" || !detail.Test.Running || detail.Test.FinishedAt != nil {
		t.Fatalf("while the re-test runs = %+v; want run 2 running", detail.Test)
	}
	cards.test.Running = false
	cards.test.FinishedAt = e.clock.Now()
	e.getWorkerJSON(t, cookie, "/api/v2/workers/local", &detail)
	if detail.Test == nil || detail.Test.RunID != "2" || detail.Test.Running {
		t.Fatalf("after the re-test = %+v; want run 2 finished", detail.Test)
	}
	if want := e.clock.Now().UTC().Format(time.RFC3339); detail.Test.FinishedAt == nil || *detail.Test.FinishedAt != want {
		t.Errorf("finishedAt = %v, want %q", detail.Test.FinishedAt, want)
	}
}

// A second click while a run is going is refused with a sentence: the first run's results are still coming.
func TestCapabilitiesTestWhileRunningIsRefused(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	cards.run = "" // a pass is going, and it has no run id to hand out
	e.cards = cards
	e.ready()
	cookie := e.setup()

	rec := e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusConflict || code != "worker_busy" {
		t.Errorf("second click = %d %q; want 409 worker_busy", rec.Code, code)
	}
}

// An unknown worker is page 10's 404, and nothing is tested.
func TestCapabilitiesTestUnknownWorker(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	e.cards = cards
	e.ready()
	cookie := e.setup()

	rec := e.do(http.MethodPost, "/api/v2/workers/nope/capabilities/test", "", write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusNotFound || code != "worker_not_found" {
		t.Errorf("unknown worker = %d %q; want 404 worker_not_found", rec.Code, code)
	}
	if len(cards.tested) != 0 {
		t.Errorf("tested = %v; want nothing for an unknown worker", cards.tested)
	}
}

// A remote worker's encoders cannot be tested from this computer (they come in stage 4), so it is refused.
func TestCapabilitiesTestRemoteWorkerIsOffline(t *testing.T) {
	e := newEnv(t, false)
	cards := qsvCards()
	e.cards = cards
	e.ready()
	cookie := e.setup()
	e.exec(t, `INSERT INTO workers(id, name, address, local, slots, gpu_slots)
		VALUES('studio', 'Studio', '10.0.0.5', 0, 1, 0)`)

	rec := e.do(http.MethodPost, "/api/v2/workers/studio/capabilities/test", "", write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusConflict || code != "worker_offline" {
		t.Errorf("remote worker = %d %q; want 409 worker_offline", rec.Code, code)
	}
	if len(cards.tested) != 0 {
		t.Errorf("tested = %v; want nothing for a worker that isn't here", cards.tested)
	}
	// Nor does the remote worker's item borrow this computer's run: only this computer's encoders are tested here.
	var list []workerJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers", &list)
	for _, row := range list {
		if row.ID == "studio" && row.Test != nil {
			t.Errorf("remote worker's test = %+v; want none", row.Test)
		}
	}
}

// A machine whose detector could not be built has nothing to run the tests, and says so rather than failing.
func TestCapabilitiesTestWithoutADetector(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	rec := e.do(http.MethodPost, "/api/v2/workers/local/capabilities/test", "", write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, rec); rec.Code != http.StatusConflict || code != "encoder_test_unavailable" {
		t.Errorf("no detector = %d %q; want 409 encoder_test_unavailable", rec.Code, code)
	}
}
