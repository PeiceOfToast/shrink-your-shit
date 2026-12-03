// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// The pause on a paired machine (remote workers PR 5): Pause, Stop now and the all-workers switch are the same stored
// pause the claim gate reads, so a remote worker takes no new file and its row says so.

// TestARemoteWorkersPauseIsThePageButton: Pause on a paired machine's page stops its claims, its running file is left
// to finish, and Resume lets it claim again.
func TestARemoteWorkersPauseIsThePageButton(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	// Two places on its processor, so the first job leaves room for the second: the merge brought the claim's
	// per-family places, and a worker with one place would rightly take nothing while that job runs.
	if rec := e.do(http.MethodPatch, "/api/v2/workers/"+a.WorkerID,
		`{"encoders":[{"family":"cpu","slots":2}]}`, write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("two places on the paired worker = %d %s", rec.Code, rec.Body)
	}
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	enqueueJob(t, e, lib, "two.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("the first claim took nothing; two jobs are waiting")
	}
	first, _ := strconv.ParseInt(c.Job.ID, 10, 64)

	// Pause: the row says so, and the next claim takes nothing.
	rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/pause", `{"finish":true}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause a remote worker = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || !row.Paused {
		t.Fatalf("the paused remote worker's row = %+v; want paused", row)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim while the remote worker is paused took %+v; want nothing", c.Job)
	}
	// Its running file finishes as ever: the renew is answered and the result is taken.
	if rec := renewAs(t, e, a.Token, claimBody(t, c)); rec.Code != http.StatusOK {
		t.Fatalf("renew while paused = %d %s; want the lease kept", rec.Code, rec.Body)
	}

	// Resume: it claims again.
	if rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/resume", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.Paused {
		t.Fatalf("the resumed remote worker's row = %+v; want not paused", row)
	}
	// The other job was waiting all along, so this claim proves the resume: with the job still waiting the paused
	// claim above could only have been held by the pause.
	if again := claimed(t, claimAs(t, e, a.Token)); again.Job == nil || again.Job.ID == c.Job.ID {
		t.Fatalf("the claim after resume = %+v; want the other waiting job", again.Job)
	}
	if j, err := e.queue.Get(ctx, first); err != nil || j.State != jobs.Running {
		t.Fatalf("the first job = %+v, %v; want it still running under the paused worker", j, err)
	}
}

// TestStopNowPutsARemoteWorkersFileBack: Stop now on a paired machine pauses it and puts its running job back to
// waiting, not a try; its next renew is answered lease_gone, which is how the run on that machine stops itself.
func TestStopNowPutsARemoteWorkersFileBack(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("no job")
	}
	rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/pause", `{"finish":false}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop now on a remote worker = %d %s", rec.Code, rec.Body)
	}
	row := findWorker(t, e, cookie, a.WorkerID)
	if row == nil || !row.Paused || row.State != "idle" {
		t.Fatalf("the stopped remote worker's row = %+v; want paused and idle", row)
	}
	j, err := e.queue.Get(ctx, jobID)
	if err != nil || j.State != jobs.Waiting || j.StartedAt != nil {
		t.Fatalf("the job after Stop now = %+v, %v; want waiting with no worker", j, err)
	}
	if rec := renewAs(t, e, a.Token, claimBody(t, c)); rec.Code != http.StatusConflict {
		t.Fatalf("renew after Stop now = %d %s; want 409 lease_gone", rec.Code, rec.Body)
	}
	// The claim after a resume takes the same job again: its attempt was not a try.
	if rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/resume", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body)
	}
	if again := claimed(t, claimAs(t, e, a.Token)); again.Job == nil || again.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim after resume = %+v; want job %d", again.Job, jobID)
	}
}

// TestStopNowToleratesAJobThatFinishedFirst: a job that finishes between the running read and its requeue has
// nothing to put back. Stop now still pauses the worker, answers 200, and the finished job keeps its result; a
// requeue refused for any other reason is still a failure.
func TestStopNowToleratesAJobThatFinishedFirst(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("no job")
	}
	var finished error
	e.srv.beforeStopRequeue = func() {
		finished = e.queue.Finish(ctx, jobID, c.Job.Attempt, jobs.Result{
			Verdict: jobs.VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400,
		})
	}
	rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/pause", `{"finish":false}`, write(withSession(cookie)), false)
	if finished != nil {
		t.Fatalf("the job's finish in the gap = %v", finished)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("stop now with a job that finished first = %d %s; want it tolerated", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || !row.Paused || row.State != "idle" {
		t.Fatalf("the stopped row = %+v; want paused and idle", row)
	}
	j, err := e.queue.Get(ctx, jobID)
	if err != nil || j.State != jobs.Done || j.Outcome != "smaller" {
		t.Fatalf("the job after the race = %+v, %v; want done, smaller", j, err)
	}
}

// TestPauseAllHoldsAPairedMachineToo: the all-workers switch works without a worker in this process, holds a paired
// machine's claims, says so on its row, and the summary's paused flag agrees.
func TestPauseAllHoldsAPairedMachineToo(t *testing.T) {
	e := newEnv(t, true) // no worker in this process
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")

	rec := e.do(http.MethodPost, "/api/v2/workers/all/drain", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause all = %d %s", rec.Code, rec.Body)
	}
	var list []workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	paused := false
	for _, row := range list {
		if row.ID == a.WorkerID {
			paused = row.Paused && row.PausedGlobally
		}
	}
	if !paused {
		t.Fatalf("the drain's rows = %+v; want the paired machine paused for all", list)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("a claim during pause all took %+v; want nothing", c.Job)
	}
	if !summaryPaused(t, e, cookie) {
		t.Error("summary.workers.paused = false after pause all; want true without a local worker")
	}

	if rec := e.do(http.MethodPost, "/api/v2/workers/all/start", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("start all = %d %s", rec.Code, rec.Body)
	}
	if summaryPaused(t, e, cookie) {
		t.Error("summary.workers.paused = true after start all; want false")
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job == nil {
		t.Fatal("the claim after start all took nothing; want the waiting job")
	}
}

// summaryPaused reads the dashboard's all-workers pause flag.
func summaryPaused(t *testing.T, e *env, cookie *http.Cookie) bool {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/summary", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary = %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Workers struct {
			Paused bool `json:"paused"`
		} `json:"workers"`
	}
	decodeInto(t, rec, &out)
	return out.Workers.Paused
}
