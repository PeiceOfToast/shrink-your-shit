// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// A no-mount job's parts wait in a folder beside the job's source on this server (remote workers PR 4). The folder
// belongs to the finish that settles the job, and to the lease sweep when the machine never says finish at all.

// TestNoMountFinishSweepsAPartialUpload: a job that finishes without a staged file (the upload was too large, or the
// run failed) leaves nothing behind: the finish removes the folder its parts were in.
func TestNoMountFinishSweepsAPartialUpload(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	if code, _, body := c.transfer(http.MethodPut, c.partPath("video", 0), "abc", map[string]string{"Upload-Offset": "0"}); code != http.StatusOK {
		t.Fatalf("the partial upload = %d %s", code, body)
	}
	folder := filepath.Dir(c.partFile(t, "out.mkv"))
	rec := finishAs(t, c.e, c.a.Token, remote.FinishCall{
		ID: c.job.ID, Attempt: c.job.Attempt, LeaseID: c.job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "bigger_kept",
			Reason: "The new file is not smaller, so the original was kept."},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the upload folder of a finished job is still there: %v", err)
	}
}

// TestNoMountUploadIsSweptWhenTheLeaseEnds: a machine that vanishes mid-upload never says finish, so the lease sweep
// removes what it left and the job goes back to the queue.
func TestNoMountUploadIsSweptWhenTheLeaseEnds(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	if code, _, body := c.transfer(http.MethodPut, c.partPath("video", 0), "abc", map[string]string{"Upload-Offset": "0"}); code != http.StatusOK {
		t.Fatalf("the partial upload = %d %s", code, body)
	}
	folder := filepath.Dir(c.partFile(t, "out.mkv"))
	c.e.clock.Advance(remote.LeaseFor + time.Second)

	// The next call on the wire sweeps first, then answers the lease it no longer holds.
	code, _, _ := c.transfer(http.MethodHead, c.partPath("video", 0), "", nil)
	if code != http.StatusConflict {
		t.Fatalf("a call on an expired lease = %d; want 409", code)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the upload folder is still there after the lease ended: %v", err)
	}
	jobID, err := strconv.ParseInt(c.job.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	state, at, leaseID, tries := jobLease(t, c.e, jobID)
	if state != "waiting" || at != nil || leaseID != "" || tries != 0 {
		t.Errorf("the job after its lease ended = %s, lease %q until %v, %d tries; want waiting by nobody",
			state, leaseID, at, tries)
	}
}

// TestNoMountFinishCommitsTheUploadFolder: a staged no-mount report hands the commit the folder the uploads went in,
// the video part's place in it, and NoMount, so the server re-checks the uploaded file rather than a folder it can
// see.
func TestNoMountFinishCommitsTheUploadFolder(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	if code, _, body := c.transfer(http.MethodPut, c.partPath("video", 0), "smaller", map[string]string{"Upload-Offset": "0"}); code != http.StatusOK {
		t.Fatalf("the upload = %d %s", code, body)
	}
	var got *flow.CommitInput
	c.e.commit = func(_ context.Context, in flow.CommitInput) flow.Result {
		got = &in
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: 7, Message: "Saved one-shrunk.mkv"}
	}
	c.e.ready()
	rec := finishAs(t, c.e, c.a.Token, remote.FinishCall{
		ID: c.job.ID, Attempt: c.job.Attempt, LeaseID: c.job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: 7,
			Staged: &remote.StagedRun{Name: "one-shrunk.mkv"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if got == nil {
		t.Fatal("the server never committed the uploaded file")
	}
	jobID, err := strconv.ParseInt(c.job.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	folder := transferFolder(c.source, jobID, c.job.LeaseID)
	if !got.NoMount {
		t.Error("the commit was not told the file came over the wire")
	}
	if got.Staged.Folder != folder || got.Staged.Path != filepath.Join(folder, "out.mkv") {
		t.Errorf("the commit got folder %q, path %q; want the upload folder and its video part",
			got.Staged.Folder, got.Staged.Path)
	}
	if got.Staged.Name != "one-shrunk.mkv" || got.Source != c.source {
		t.Errorf("the commit got name %q of %q; want one-shrunk.mkv of the server's source",
			got.Staged.Name, got.Source)
	}
}
