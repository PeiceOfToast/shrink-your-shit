// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The no-mount library (remote workers PR 4, proposal §3 "No mount"): a machine that does not see the library's
// disk takes its jobs anyway. The claim carries no path and the two calls that move the bytes instead.

// TestClaimWithoutAFolderCarriesTheTransfer: a library saved with no folder on the machine is a no-mount mapping.
// The page takes it without a folder test, the claim gives no path, and it names the original's file and the two
// transfer calls that stand in for the folder.
func TestClaimWithoutAFolderCarriesTheTransfer(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(lib.ID, 10), "", "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save a library with no folder = %d %s; want 200", rec.Code, rec.Body)
	}
	// No folder test is passed, and none is needed: there is no folder on that machine to prove.
	var detail workerDetailJSON
	rec := e.do(http.MethodGet, "/api/v2/workers/"+a.WorkerID, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker detail = %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Libraries) != 1 || detail.Libraries[0].WorkerPath != "" || detail.Libraries[0].Test.State != remote.TestUntested {
		t.Fatalf("the saved library = %+v; want an untested mapping with no folder", detail.Libraries)
	}
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim = %+v; want job %d", c.Job, jobID)
	}
	if c.Job.Path != "" {
		t.Errorf("the claim's path = %q; want none: the machine does not see the library", c.Job.Path)
	}
	if c.Job.Name != "one.mkv" {
		t.Errorf("the claim's name = %q; want the original's own name", c.Job.Name)
	}
	if c.Job.Library.WorkerPath != "" {
		t.Errorf("the claim's library folder = %q; want none", c.Job.Library.WorkerPath)
	}
	want := remote.Transfer{
		File:   remote.TransferFile(c.Job.ID, c.Job.Attempt, c.Job.LeaseID),
		Upload: remote.TransferUpload(c.Job.ID, c.Job.Attempt, c.Job.LeaseID),
	}
	if c.Job.Transfer == nil || *c.Job.Transfer != want {
		t.Errorf("the claim's transfer = %+v; want %+v", c.Job.Transfer, want)
	}
	if c.Job.Size != 1000 || c.Job.FileID != "fid-one.mkv" || c.Job.Workflow.Revision != 1 {
		t.Errorf("the claim's file = size %d id %q rev %d; want the scan's record and the published revision",
			c.Job.Size, c.Job.FileID, c.Job.Workflow.Revision)
	}
}

// TestMountedClaimCarriesNoTransfer: a library with a folder is the mounted path still: a path, the file's name,
// and no transfer calls.
func TestMountedClaimCarriesNoTransfer(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("no job")
	}
	if c.Job.Path == "" || c.Job.Transfer != nil {
		t.Errorf("the mounted claim = path %q transfer %+v; want a path and no transfer", c.Job.Path, c.Job.Transfer)
	}
	if c.Job.Name != "one.mkv" {
		t.Errorf("the claim's name = %q; want one.mkv", c.Job.Name)
	}
}

// TestWorkerPathMustBeAbsoluteWhenGiven keeps the old rule for the mounted path: a relative folder is still refused,
// so an empty one is the only way to ask for a transfer.
func TestWorkerPathMustBeAbsoluteWhenGiven(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(lib.ID, 10), "relative/clips", "read_write"),
	}}))
	if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte(`libraries[0].workerPath`)) {
		t.Fatalf("a relative folder = %d %s; want 400 naming workerPath", rec.Code, rec.Body)
	}
}
