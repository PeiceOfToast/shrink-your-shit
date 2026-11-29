// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// A commit's result is written on a bound of its own, created once the commit returns: a commit that runs to its
// whole bound must still have its result recorded, not answered 500 with the job left running under a spent lease
// (review rw3b).

// aStagedFinish claims the job and sends stagedSetup's staging folder back as the run's result.
func aStagedFinish(t *testing.T, e *env, token, folder, stagedPath string, ident safety.Ident) *httptest.ResponseRecorder {
	t.Helper()
	c := claimed(t, claimAs(t, e, token))
	body := mustJSON(t, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
	})
	return e.do(http.MethodPost, "/api/worker/v2/finish", body,
		map[string]string{"Authorization": "Bearer " + token}, false)
}

// TestACommitThatUsesItsWholeBoundStillEndsDone: the commit runs until its own bound ends and then reports the file
// placed. The result's write gets a bound of its own, so the job ends done and the file's report is recorded.
func TestACommitThatUsesItsWholeBoundStillEndsDone(t *testing.T) {
	e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
	e.srv.commitTimeout = 50 * time.Millisecond
	e.srv.recordWait = time.Second
	stagedPath := filepath.Join(folder, "out.mkv")
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		<-ctx.Done() // a share that stopped answering runs the commit to its whole bound
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready()
	rec := aStagedFinish(t, e, a.Token, folder, stagedPath, ident)
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s; a commit that used its whole bound still records its result", rec.Code, rec.Body)
	}
	if state, at, leaseID, tries := jobLease(t, e, jobID); state != "done" || at != nil || leaseID != "" || tries != 0 {
		t.Fatalf("the job = %s, lease %q until %v, %d tries; want done once", state, leaseID, at, tries)
	}
}

// TestACommitThatGivesUpAtItsBoundRecordsItsFailure: the commit gives up when its bound ends without placing
// anything, and the result's own bound still writes that failure: the job ends failed, not running.
func TestACommitThatGivesUpAtItsBoundRecordsItsFailure(t *testing.T) {
	e, _, a, jobID, _, folder, ident := stagedSetup(t)
	e.srv.commitTimeout = 50 * time.Millisecond
	e.srv.recordWait = time.Second
	stagedPath := filepath.Join(folder, "out.mkv")
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		<-ctx.Done() // the commit gave up at its bound
		return flow.Result{Outcome: flow.OutcomeFatal, Reason: "save.timeout", Message: "The save ran out of time."}
	}
	e.ready()
	rec := aStagedFinish(t, e, a.Token, folder, stagedPath, ident)
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s; a commit that gave up at its bound still records the failure", rec.Code, rec.Body)
	}
	if state, at, leaseID, _ := jobLease(t, e, jobID); state != "failed" || at != nil || leaseID != "" {
		t.Fatalf("the job = %s, lease %q until %v; want failed and no lease", state, leaseID, at)
	}
	var code, reason string
	if err := e.db.Read().QueryRow(`SELECT failure_code, reason FROM jobs WHERE id = ?`, jobID).Scan(&code, &reason); err != nil {
		t.Fatal(err)
	}
	if code != "save.timeout" || reason != "The save ran out of time." {
		t.Fatalf("the job's failure = %q %q; want the commit's own", code, reason)
	}
}
