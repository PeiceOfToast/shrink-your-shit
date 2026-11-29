// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestFinishWaitsPastTheServersCommitBound: a finish waits longer than the server's commit bound, so a commit that
// runs its whole bound still has its answer delivered; the other calls keep the short timeout (review #1003
// re-review).
func TestFinishWaitsPastTheServersCommitBound(t *testing.T) {
	if finishWait <= CommitTimeout {
		t.Fatalf("finishWait = %v; a finish must wait past the server's %v commit bound", finishWait, CommitTimeout)
	}
	// A server that answers only after a delay longer than the client's own timeout: the finish still hears it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := &Client{Address: srv.URL, HTTP: &http.Client{Timeout: 20 * time.Millisecond}}
	c.token = "test-token"
	err := c.Finish(context.Background(), ClaimedJob{ID: "1", Attempt: 1, LeaseID: NewLeaseID()}, Result{Verdict: "done"}, nil)
	if err != nil {
		t.Fatalf("a finish that outlasted the client's short timeout = %v; want the answer waited for", err)
	}
	// A no-mount job's commit re-checks the uploaded file under its longer bound, so its finish waits past that,
	// and a mounted job's finish keeps the shorter wait.
	if uploadFinishWait <= UploadCommitTimeout {
		t.Fatalf("uploadFinishWait = %v; a no-mount finish must wait past the server's %v bound", uploadFinishWait, UploadCommitTimeout)
	}
	if got := finishWaitFor(ClaimedJob{Transfer: &Transfer{File: "/file"}}); got != uploadFinishWait {
		t.Fatalf("a no-mount finish waits %v; want past the upload's own bound (%v)", got, uploadFinishWait)
	}
	if got := finishWaitFor(ClaimedJob{}); got != finishWait {
		t.Fatalf("a mounted finish waits %v; want %v", got, finishWait)
	}
}
