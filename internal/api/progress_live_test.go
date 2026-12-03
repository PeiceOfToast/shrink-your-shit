package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// liveProgressWire is a running job's progress as the Jobs list and the overview send it.
type liveProgressWire struct {
	Pct     *float64 `json:"pct"`
	Speed   *float64 `json:"speed"`
	EtaMs   *int64   `json:"etaMs"`
	FPS     *float64 `json:"fps"`
	Encoder *string  `json:"encoder"`
}

// claimWaitingJob claims the one job still waiting (the fixture's one.mkv) and emits a progress event for it.
func claimWaitingJob(t *testing.T, f *jobsFixture) int64 {
	t.Helper()
	j, err := f.q.Claim(context.Background(), "local", jobs.ClaimOptions{})
	if err != nil || j == nil {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	return j.ID
}

func emitLiveProgress(t *testing.T, f *jobsFixture, id int64) {
	t.Helper()
	if err := f.e.bus.Emit(events.Event{JobID: id, Kind: events.KindProgress, Level: events.LevelInfo, Source: "flow",
		StepIndex: 1, StepName: "Encode",
		Progress: &events.Progress{Pct: 42, Speed: 1.5, ETAms: 90000, FPS: 24, Encoder: "Intel Quick Sync", Steps: 3}}); err != nil {
		t.Fatal(err)
	}
}

// A running job's item on the Jobs list and in the overview's running list carries its live progress and encoder.
// A waiting job carries none.
func TestRunningJobsShowTheirLiveProgress(t *testing.T) {
	f := newJobsFixture(t)
	id := claimWaitingJob(t, f)
	emitLiveProgress(t, f, id)
	want := liveProgressWire{Pct: ptrF(42), Speed: ptrF(1.5), EtaMs: ptrI(90000), FPS: ptrF(24), Encoder: ptrS("Intel Quick Sync")}

	var page struct {
		Items []struct {
			ID       string            `json:"id"`
			State    string            `json:"state"`
			Progress *liveProgressWire `json:"progress"`
			Encoder  *string           `json:"encoder"`
		} `json:"items"`
	}
	decodeInto(t, f.get("/api/v2/jobs?state=running"), &page)
	if len(page.Items) != 1 || page.Items[0].State != "running" {
		t.Fatalf("running items = %+v; want the claimed job", page.Items)
	}
	checkLive(t, "jobs list", page.Items[0].Progress, page.Items[0].Encoder, want)

	var overview struct {
		Running []struct {
			ID       string            `json:"id"`
			Progress *liveProgressWire `json:"progress"`
			Encoder  *string           `json:"encoder"`
		} `json:"running"`
	}
	decodeInto(t, f.get("/api/v2/overview"), &overview)
	if len(overview.Running) != 1 {
		t.Fatalf("overview running = %+v; want the claimed job", overview.Running)
	}
	checkLive(t, "overview", overview.Running[0].Progress, overview.Running[0].Encoder, want)

	var all struct {
		Items []struct {
			State    string            `json:"state"`
			Progress *liveProgressWire `json:"progress"`
		} `json:"items"`
	}
	decodeInto(t, f.get("/api/v2/jobs"), &all)
	for _, it := range all.Items {
		if it.State != "running" && it.Progress != nil {
			t.Errorf("a %s job carries progress %+v; want null", it.State, it.Progress)
		}
	}
}

func checkLive(t *testing.T, where string, p *liveProgressWire, enc *string, want liveProgressWire) {
	t.Helper()
	if p == nil {
		t.Fatalf("%s: progress is null; want the live numbers", where)
	}
	if p.Pct == nil || *p.Pct != *want.Pct || p.Speed == nil || *p.Speed != *want.Speed ||
		p.EtaMs == nil || *p.EtaMs != *want.EtaMs || p.FPS == nil || *p.FPS != *want.FPS {
		t.Errorf("%s: progress = %+v; want pct 42, speed 1.5, etaMs 90000, fps 24", where, p)
	}
	if enc == nil || *enc != "Intel Quick Sync" {
		t.Errorf("%s: encoder = %v; want Intel Quick Sync", where, enc)
	}
}

// The global stream sends each progress as a progress frame with the job, its step and the numbers. It has no id
// line, so it never moves the cursor.
func TestGlobalStreamSendsTheProgressFrame(t *testing.T) {
	f := newJobsFixture(t)
	id := claimWaitingJob(t, f)
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "0")
	defer body.Close()
	time.Sleep(50 * time.Millisecond)
	emitLiveProgress(t, f, id)

	var got sseFrame
	for {
		fr := nextFrame(t, frames, "the progress frame")
		if fr.event == "progress" {
			got = fr
			break
		}
	}
	if got.id != "" {
		t.Errorf("progress frame has an id line %q; want none", got.id)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(got.data), &m); err != nil {
		t.Fatalf("progress frame data %q: %v", got.data, err)
	}
	if fmt.Sprint(m["jobId"]) != strconv.FormatInt(id, 10) {
		t.Errorf("jobId = %v; want %d", m["jobId"], id)
	}
	if m["pct"] != 42.0 || m["fps"] != 24.0 || m["speed"] != 1.5 || m["etaMs"] != 90000.0 || m["encoder"] != "Intel Quick Sync" {
		t.Errorf("progress frame = %s; want pct, speed, etaMs, fps and encoder", got.data)
	}
	step, _ := m["step"].(map[string]any)
	if step == nil || step["index"] != 1.0 || step["count"] != 3.0 || step["name"] != "Encode" {
		t.Errorf("progress frame step = %v; want index 1 of 3, name Encode", m["step"])
	}
}

// A remote worker's progress, sent in a renew, reaches the same live progress the local jobs read.
func TestAWorkersProgressReachesTheLiveProgress(t *testing.T) {
	e, _, a, _ := eventsSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	rec := renewAs(t, e, a.Token, remote.RenewCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Events: []remote.Event{{
			TS: e.clock.Now(), Level: "info", Kind: "progress", Message: "Encoded 42%",
			Progress: &events.Progress{Pct: 42, Speed: 1.5, ETAms: 90000, FPS: 24, Encoder: "Intel Quick Sync"},
		}},
	})
	if rec.Code != 200 {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body)
	}
	id, _ := strconv.ParseInt(c.Job.ID, 10, 64)
	p, ok := e.bus.LiveProgress(id)
	if !ok || p.Pct != 42 || p.Encoder != "Intel Quick Sync" || p.FPS != 24 {
		t.Errorf("worker progress = %+v, %v; want the worker's numbers", p, ok)
	}
}

func ptrF(v float64) *float64 { return &v }
func ptrI(v int64) *int64     { return &v }
func ptrS(v string) *string   { return &v }

// The global stream's progress frame has a golden of its own, written from the same function the stream uses, so
// the UI's ProgressFrame type is checked against the real shape.
func TestContractProgressFrameGolden(t *testing.T) {
	e := events.Event{JobID: 42, StepIndex: 1, StepName: "Encode",
		Progress: &events.Progress{Pct: 42, Speed: 1.5, ETAms: 90000, FPS: 24, Encoder: "Intel Quick Sync", Steps: 3}}
	body, err := json.Marshal(progressFrameOf(e))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	rec.Code = http.StatusOK
	rec.Body.Write(body)
	writeGolden(t, "progress-frame", "ProgressFrame", http.MethodGet, "/api/v2/events", rec)
}

// A running job's item on the Jobs list has a golden of its own: the live progress, the encoder and the step.
func TestContractRunningJobsGolden(t *testing.T) {
	f := newJobsFixture(t)
	id := claimWaitingJob(t, f)
	emitLiveProgress(t, f, id)
	rec := f.get("/api/v2/jobs?state=running")
	writeGolden(t, "jobs-running", "JobsPage", http.MethodGet, "/api/v2/jobs?state=running", rec)
}

// A running job's detail carries its source size as sizeBeforeBytes: the size is only written when the run ends,
// so while it runs the size comes from the file the library recorded.
func TestRunningJobDetailShowsItsSourceSize(t *testing.T) {
	f := newJobsFixture(t)
	id := claimWaitingJob(t, f)
	var detail struct {
		SizeBeforeBytes int64 `json:"sizeBeforeBytes"`
	}
	decodeInto(t, f.get(fmt.Sprintf("/api/v2/jobs/%d", id)), &detail)
	if detail.SizeBeforeBytes != 1000 {
		t.Errorf("running job sizeBeforeBytes = %d; want the source's 1000", detail.SizeBeforeBytes)
	}
}
