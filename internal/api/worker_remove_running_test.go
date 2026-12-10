// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// A removal that lands while the worker's finish is committing leaves that job to the finish: the commit places its
// file, the finish is answered, and the job ends done. Nothing is put back under the file the commit replaced.
func TestRemovingAWorkerLeavesTheJobItIsCommittingToItsFinish(t *testing.T) {
	e, cookie, a, jobID, libPath, folder, ident := stagedSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	stagedPath := filepath.Join(folder, "out.mkv")
	started := make(chan struct{})
	release := make(chan struct{})
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		close(started)
		<-release // the commit is placing its file while the worker is removed
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready() // after the commit double, as the staged-finish tests set it up
	body := mustJSON(t, remote.FinishCall{ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}}})
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		finished <- e.do(http.MethodPost, "/api/worker/v2/finish", body, workerAuth(a.Token), false)
	}()
	select {
	case <-started:
	case fin := <-finished:
		t.Fatalf("the finish answered %d %s before its commit ran", fin.Code, fin.Body)
	case <-time.After(10 * time.Second):
		t.Fatal("the commit never started")
	}

	rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove during the commit = %d %s; want 204", rec.Code, rec.Body)
	}
	close(release)
	var fin *httptest.ResponseRecorder
	select {
	case fin = <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the finish never returned")
	}
	if fin.Code != http.StatusOK {
		t.Fatalf("the finish after the remove = %d %s; want the commit to complete and be answered", fin.Code, fin.Body)
	}
	if state, at, leaseID, tries := jobLease(t, e, jobID); state != "done" || at != nil || leaseID != "" || tries != 0 {
		t.Fatalf("the job = %s, lease %q until %v, %d tries; want done once", state, leaseID, at, tries)
	}
	var outcome string
	if err := e.db.Read().QueryRow(`SELECT COALESCE(outcome, '') FROM job_attempts WHERE job_id = ? AND attempt = ?`,
		jobID, c.Job.Attempt).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome == "requeued" {
		t.Errorf("the attempt was requeued while its commit ran; the commit's file was already replaced")
	}
	if rec := claimAs(t, e, a.Token); rec.Code != http.StatusUnauthorized || !jsonHas(rec, `"worker_removed"`) {
		t.Errorf("claim after the remove = %d %s; want 401 worker_removed", rec.Code, rec.Body)
	}
}

// The #1089 N1 case: the commit overruns its bound by more than the release's margin (the reviewer's scenario: the fake
// clock moves CommitTimeout+15 s while the commit is blocked), then the worker is removed. The job is committing, so the
// removal leaves it to the finish: it stays running, and the finish is answered and the job ends done.
func TestRemovingAWorkerLeavesAFinishThatOutlastsItsCommitBound(t *testing.T) {
	e, cookie, a, jobID, libPath, folder, ident := stagedSetup(t)
	c := claimed(t, claimAs(t, e, a.Token))
	stagedPath := filepath.Join(folder, "out.mkv")
	started := make(chan struct{})
	release := make(chan struct{})
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		close(started)
		<-release
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready()
	body := mustJSON(t, remote.FinishCall{ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}}})
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		finished <- e.do(http.MethodPost, "/api/worker/v2/finish", body, workerAuth(a.Token), false)
	}()
	select {
	case <-started:
	case fin := <-finished:
		t.Fatalf("the finish answered %d %s before its commit ran", fin.Code, fin.Body)
	case <-time.After(10 * time.Second):
		t.Fatal("the commit never started")
	}

	// The commit is still placing its file, past its bound by more than the release's margin.
	e.clock.Advance(remote.CommitTimeout + 15*time.Second)
	rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove during the overrun commit = %d %s; want 204", rec.Code, rec.Body)
	}
	if state, _, _, _ := jobLease(t, e, jobID); state != "running" {
		t.Fatalf("the job is %s after the remove; want running: the removal put back a job whose commit is placing its file", state)
	}
	close(release)
	var fin *httptest.ResponseRecorder
	select {
	case fin = <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the finish never returned")
	}
	if fin.Code != http.StatusOK {
		t.Fatalf("the finish after the remove = %d %s; want the commit to complete and be answered", fin.Code, fin.Body)
	}
	if state, _, _, _ := jobLease(t, e, jobID); state != "done" {
		t.Fatalf("the job = %s; want done", state)
	}
	if rec := claimAs(t, e, a.Token); rec.Code != http.StatusUnauthorized || !jsonHas(rec, `"worker_removed"`) {
		t.Errorf("claim after the remove = %d %s; want 401 worker_removed", rec.Code, rec.Body)
	}
}

// A removal puts back the upload folder of each job it released, and only those: the folder of a job the worker was
// running is swept with it.
func TestRemovingAWorkerSweepsTheUploadFolderOfTheJobsItHeld(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	var path string
	if err := e.db.Read().QueryRow(`SELECT COALESCE(path, '') FROM jobs WHERE id = ?`, jobID).Scan(&path); err != nil {
		t.Fatal(err)
	}
	folder := transferFolder(path, jobID, c.Job.LeaseID)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "part.bin"), []byte("uploaded"), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s; want 204", rec.Code, rec.Body)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the removed worker's upload folder is still there (%v)", err)
	}
}

// A removal forgets the stall watch of the leases it put back, so a later lease never inherits their last position.
func TestRemovingAWorkerForgetsTheStallWatchOfItsJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	e.srv.stalledProgress(c.Job.LeaseID, &remote.Progress{}, time.Now())
	if !watched(e, c.Job.LeaseID) {
		t.Fatal("the lease's stall watch was not set up")
	}

	rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s; want 204", rec.Code, rec.Body)
	}
	if watched(e, c.Job.LeaseID) {
		t.Errorf("the removed job's lease is still in the stall watch")
	}
}

// watched says whether a lease is in the stall watch.
func watched(e *env, lease string) bool {
	e.srv.progMu.Lock()
	defer e.srv.progMu.Unlock()
	_, ok := e.srv.prog[lease]
	return ok
}
