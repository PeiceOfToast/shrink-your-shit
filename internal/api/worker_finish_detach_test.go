// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The finish records a commit's result on the server's own context: a worker's client gives up long before a commit
// can, and a file the server has already placed must still be the job's result (review #1003 re-review).

// TestAFinishOutlastingTheWorkersCallStillEndsDone: a real HTTP client times out while the commit is still running,
// so its answer never reaches it. The commit and the result are recorded on the server's context, so the job ends
// done once and a later sweep leaves it done.
func TestAFinishOutlastingTheWorkersCallStillEndsDone(t *testing.T) {
	e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
	stagedPath := filepath.Join(folder, "out.mkv")
	requestDone := make(chan struct{})
	committed := make(chan struct{})
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		// The server must have seen the client's hang-up before the commit does anything. Without this wait the
		// commit sometimes ran before the cancel reached the server, so a finish on the caller's own context
		// passed now and then.
		select {
		case <-requestDone:
		case <-time.After(10 * time.Second):
			t.Errorf("the worker's hang-up never reached the server")
		}
		if err := ctx.Err(); err != nil {
			t.Errorf("the commit ran on the worker's context, which went with its call: %v", err)
		}
		close(committed)
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		go func(done <-chan struct{}) {
			<-done
			close(requestDone)
		}(r.Context().Done())
		e.srv.ServeHTTP(w, r)
	}))
	defer ts.Close()

	body := mustJSON(t, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
	})
	// A client that gives up long before the commit's bound: the call that places the file has no answer.
	client := &http.Client{Timeout: 250 * time.Millisecond}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		ts.URL+"/api/worker/v2/finish", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	req.Header.Set("X-SYP-Worker", workerAuth(a.Token)["X-SYP-Worker"])
	if _, err := client.Do(req); err == nil {
		t.Fatal("a finish answered while its commit was still running")
	}
	<-committed

	// The server records the result after its caller has gone.
	deadline := time.Now().Add(10 * time.Second)
	var state string
	for time.Now().Before(deadline) {
		state, _, _, _ = jobLease(t, e, jobID)
		if state == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, at, leaseID, tries := jobLease(t, e, jobID); state != "done" || at != nil || leaseID != "" || tries != 0 {
		t.Fatalf("the job = %s, lease %q until %v, %d tries after its caller hung up; want done once", state, leaseID, at, tries)
	}
	// A later sweep leaves a recorded result alone: no requeue, no second try.
	e.clock.Advance(remote.LeaseFor + time.Second)
	e.srv.sweepLeases(context.Background())
	if state, _, _, tries := jobLease(t, e, jobID); state != "done" || tries != 0 {
		t.Errorf("after a sweep the job = %s, %d tries; want done once", state, tries)
	}
	var attempts int
	if err := e.db.Read().QueryRow(`SELECT COUNT(*) FROM job_attempts WHERE job_id = ?`, jobID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Errorf("the job has %d attempts; a recorded result is one run", attempts)
	}
}
