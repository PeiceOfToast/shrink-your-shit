// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// The commit half of the lease wire (proposal §2 PR 3, §3 "Mounted"): a paired machine runs a job, leaves the file
// it made, and this server commits it under its own safety. These tests are the server's side: what the claim
// carries, and what the finish does with a staged report.

// TestClaimCarriesTheWorkersOwnPathAndTheRevision: the claim gives the machine what it has no database for — its
// own translated path, the scan's record of the file, and the published revision's flow.
func TestClaimCarriesTheWorkersOwnPathAndTheRevision(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	workerPath := t.TempDir()
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(lib.ID, 10), workerPath, "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save the worker's libraries = %d %s", rec.Code, rec.Body)
	}
	markTested(t, e, a.WorkerID, lib.ID)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")

	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim = %+v; want job %d", c.Job, jobID)
	}
	// The machine's folder is not the server's: the path is the translated one.
	if want := filepath.Join(workerPath, "one.mkv"); c.Job.Path != want {
		t.Errorf("path = %q, want the worker's own %q", c.Job.Path, want)
	}
	// The scan's record, as the file's row holds it, so the run can re-check the file it was handed.
	if c.Job.Size != 1000 || c.Job.MTime != 1 || c.Job.FileID != "fid-one.mkv" {
		t.Errorf("the file = size %d, mtime %d, id %q; want 1000, 1, fid-one.mkv",
			c.Job.Size, c.Job.MTime, c.Job.FileID)
	}
	if c.Job.Workflow.ID == 0 || c.Job.Workflow.Revision != 1 || len(c.Job.Workflow.Flow.Steps) == 0 {
		t.Errorf("the workflow = id %d rev %d with %d steps; want the published revision's flow",
			c.Job.Workflow.ID, c.Job.Workflow.Revision, len(c.Job.Workflow.Flow.Steps))
	}
	if c.Job.Workflow.Revision != 1 || c.Job.Library.WorkerPath != workerPath {
		t.Errorf("the machine was given revision %d on %q", c.Job.Workflow.Revision, c.Job.Library.WorkerPath)
	}
}

// stagedSetup is one claimed job and a staging folder beside its file: what the machine's run leaves for the
// server to commit.
func stagedSetup(t *testing.T) (*env, *http.Cookie, joinStateWireJSON, int64, string, string, safety.Ident) {
	t.Helper()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	// The folder is the one this job's run makes: .<stem>.job<N>.<random>.syp-tmp, named for the job.
	staged, err := safety.StageIn(lib.Path, filepath.Join(lib.Path, "one.mkv"), jobID)
	if err != nil {
		t.Fatal(err)
	}
	folder, stagedPath := staged.Folder, staged.Path
	if err := os.WriteFile(stagedPath, []byte("smaller"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := safety.Identify(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	return e, cookie, a, jobID, lib.Path, folder, ident
}

// TestStagedFinishIsCommittedByTheServer: the finish hands the commit the report mapped into the server's own
// paths, the commit runs, its result becomes the job's result, and its lines land in the job log with the
// worker's own.
func TestStagedFinishIsCommittedByTheServer(t *testing.T) {
	e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
	stagedPath := filepath.Join(folder, "out.mkv")
	var got *flow.CommitInput
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		got = &in
		// The real commit writes its lines to the bus as it places; the double says one so the test can see the
		// commit's line in the job's log.
		_ = e.bus.Emit(events.Event{JobID: in.JobID, Attempt: in.Attempt, Level: events.LevelInfo,
			Kind: events.KindNote, Message: "Saved one.mkv"})
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("no job")
	}
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
		Events: []remote.Event{{Level: "info", Code: "run.start", Message: "Starting one.mkv"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if got == nil {
		t.Fatal("the server never committed the staged file")
	}
	if got.Staged.Folder != folder || got.Staged.Path != stagedPath || got.Staged.Name != "one.mkv" {
		t.Errorf("the commit got folder %q, path %q, name %q; want %q, %q, one.mkv",
			got.Staged.Folder, got.Staged.Path, got.Staged.Name, folder, stagedPath)
	}
	if got.Staged.Ident != ident {
		t.Errorf("the commit got identity %+v; want the report's %+v", got.Staged.Ident, ident)
	}
	if got.LibraryRoot != libPath || got.Source != filepath.Join(libPath, "one.mkv") ||
		got.JobID != jobID || got.Attempt != c.Job.Attempt || got.WorkerID != a.WorkerID || got.Revision != 1 {
		t.Errorf("the commit's job = library %q source %q job %d attempt %d worker %q rev %d",
			got.LibraryRoot, got.Source, got.JobID, got.Attempt, got.WorkerID, got.Revision)
	}

	// The commit's result is the job's: done, smaller, at the path the server placed it.
	var state, outcome, reason string
	if err := e.db.Read().QueryRow(`SELECT state, COALESCE(outcome, ''), COALESCE(reason, '') FROM jobs WHERE id = ?`,
		jobID).Scan(&state, &outcome, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "done" || outcome != "smaller" || !strings.Contains(reason, "Saved one.mkv") {
		t.Errorf("the job = %s/%s (%q); want done/smaller with the commit's sentence", state, outcome, reason)
	}

	// The worker's line, the commit's line, then the job's own done line: the log reads in the order it went.
	// The bus stores on its sink's own flush, so the log is read once it has landed.
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}
	var msgs []string
	var kinds []string
	rows, err := e.db.Read().Query(`SELECT message, kind FROM events WHERE job_id = ? ORDER BY seq`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var m, k string
		if err := rows.Scan(&m, &k); err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
		kinds = append(kinds, k)
	}
	joined := strings.Join(msgs, "\n")
	if !strings.Contains(joined, "Starting one.mkv") || !strings.Contains(joined, "Saved one.mkv") {
		t.Errorf("the log = %q; want the worker's line and the commit's", msgs)
	}
	if got := indexOf(msgs, "Starting one.mkv"); got < 0 || indexOf(msgs, "Saved one.mkv") < got {
		t.Errorf("the log = %q; want the worker's line before the commit's", msgs)
	}
	if len(kinds) == 0 || kinds[len(kinds)-1] != string(events.KindDone) {
		t.Errorf("the log's lines = %v; want the done line last", kinds)
	}
}

// TestStagedFinishOfABiggerReplacedRunSettlesDone: a replace-anyway run reports bigger_replaced with its staged file;
// the server accepts it, commits it, and the job settles done with the outcome, not internal_error.
func TestStagedFinishOfABiggerReplacedRunSettlesDone(t *testing.T) {
	e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
	stagedPath := filepath.Join(folder, "out.mkv")
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		return flow.Result{Outcome: flow.OutcomeBiggerReplaced, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Replaced one.mkv"}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("no job")
	}
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "bigger_replaced", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	var state, outcome string
	if err := e.db.Read().QueryRow(`SELECT state, COALESCE(outcome, '') FROM jobs WHERE id = ?`,
		jobID).Scan(&state, &outcome); err != nil {
		t.Fatal(err)
	}
	if state != "done" || outcome != "bigger_replaced" {
		t.Errorf("the job = %s/%s; want done/bigger_replaced", state, outcome)
	}
}

// TestACommitThatOutlastsTheLeaseStillEndsDone: a commit on a slow share runs past the 60 s the finish used to hold,
// while the lease sweep ticks. The lease is held for the whole commit, so the sweep cannot put the job back and the
// finish writes the commit's result: one run, one result, and the original's replacement recorded (review #1003, 1).
func TestACommitThatOutlastsTheLeaseStillEndsDone(t *testing.T) {
	e, _, a, jobID, _, folder, ident := stagedSetup(t)
	stagedPath := filepath.Join(folder, "out.mkv")
	e.commit = func(_ context.Context, in flow.CommitInput) flow.Result {
		// The commit's own time: longer than the lease, and the sweep that runs every 10 s fires while it holds.
		e.clock.Advance(remote.LeaseFor + time.Second)
		e.srv.sweepLeases(context.Background())
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: in.Source, Message: "Saved one.mkv"}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s; want the commit's result written after it ran past the lease", rec.Code, rec.Body)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "done" || at != nil || leaseID != "" || tries != 0 {
		t.Errorf("the job = %s, lease %q until %v, %d tries; want done with no lease", state, leaseID, at, tries)
	}
	// A later sweep must not put a done job back: the commit ran once and its result stands.
	e.clock.Advance(remote.LeaseFor + time.Second)
	e.srv.sweepLeases(context.Background())
	if state, _, _, tries := jobLease(t, e, jobID); state != "done" || tries != 0 {
		t.Errorf("after another sweep the job = %s, %d tries; want done once", state, tries)
	}
	var attempts int
	if err := e.db.Read().QueryRow(`SELECT COUNT(*) FROM job_attempts WHERE job_id = ?`, jobID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Errorf("the job has %d attempts; a commit that outlasts its lease still ran once", attempts)
	}
}

// TestStagedFinishOutsideAStagingFolderIsRefused: a report that does not describe a staging folder in the job's
// library is a bad request; the commit never runs, no line is written, and the job keeps the lease it had.
func TestStagedFinishOutsideAStagingFolderIsRefused(t *testing.T) {
	e, _, a, jobID, libPath, _, _ := stagedSetup(t)
	e.commit = func(context.Context, flow.CommitInput) flow.Result {
		t.Error("the server committed a report that was not a staging folder")
		return flow.Result{}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	folder := filepath.Join(libPath, "elsewhere")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller",
			Staged: &remote.StagedRun{Folder: folder, Path: filepath.Join(folder, "out.mkv"), Name: "one.mkv"}},
	})
	if rec.Code != http.StatusBadRequest || !jsonHas(rec, `"staged"`) {
		t.Fatalf("finish = %d %s; want 400 naming the staged report", rec.Code, rec.Body)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "running" || leaseID != c.Job.LeaseID || tries != 0 || at == nil ||
		!at.Equal(e.clock.Now().Add(remote.LeaseFor)) {
		t.Errorf("the job after a refused report = %s, lease %q until %v, %d tries; want it untouched",
			state, leaseID, at, tries)
	}
}

// TestStagedFinishWithANameOutsideTheLibraryIsRefused: the report's name decides where the new file goes, so a name
// that leaves the library — a traversal, or one carrying a separator — is refused before the commit runs. The
// original is left in place and nothing is written outside the library (review #1003, M3).
func TestStagedFinishWithANameOutsideTheLibraryIsRefused(t *testing.T) {
	for _, name := range []string{"../x.mkv", "a/b.mkv", `a\b.mkv`, ".."} {
		t.Run(name, func(t *testing.T) {
			e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
			original := filepath.Join(libPath, "one.mkv")
			if err := os.WriteFile(original, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			committed := false
			e.commit = func(context.Context, flow.CommitInput) flow.Result {
				committed = true
				return flow.Result{Outcome: flow.OutcomeSmaller, Message: "Saved"}
			}
			e.ready()
			c := claimed(t, claimAs(t, e, a.Token))
			staged := &remote.StagedRun{Folder: folder, Path: filepath.Join(folder, "out.mkv"), Name: name,
				Ident: ident, SizeBefore: 1000, SizeAfter: ident.Size}
			if name == ".." {
				// ".." takes no extension, so the run's own file would be "out": the report names the folder's
				// file alone, and only the placement guard is left to refuse it.
				staged.Path = ""
			}
			rec := finishAs(t, e, a.Token, remote.FinishCall{
				ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
				Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
					Staged: staged},
			})
			if rec.Code != http.StatusBadRequest || !jsonHas(rec, `"staged"`) {
				t.Errorf("finish with name %q = %d %s; want 400 naming the staged report", name, rec.Code, rec.Body)
			}
			if committed {
				t.Error("the server committed a name that tries to leave the library")
			}
			if got, err := os.ReadFile(original); err != nil || string(got) != "original" {
				t.Errorf("the original = %q, %v; want it untouched", got, err)
			}
			// Nothing outside the library, and no file inside it under the name the report tried to write.
			for _, p := range []string{
				filepath.Join(filepath.Dir(libPath), "x.mkv"),
				filepath.Join(libPath, "x.mkv"),
				filepath.Join(libPath, "a"),
			} {
				if _, err := os.Lstat(p); err == nil {
					t.Errorf("%q was written; a refused report writes nothing", p)
				}
			}
			state, at, leaseID, tries := jobLease(t, e, jobID)
			if state != "running" || leaseID != c.Job.LeaseID || tries != 0 || at == nil ||
				!at.Equal(e.clock.Now().Add(remote.LeaseFor)) {
				t.Errorf("the job after a refused name = %s, lease %q until %v, %d tries; want it untouched",
					state, leaseID, at, tries)
			}
		})
	}
}

// TestStagedFinishWithAnotherJobsStagingFolderIsRefused: the folder is the one staged for this job, not just any
// staging folder in the library. A report naming another job's folder is a bad request: the commit never runs, and
// the other job's folder is left exactly as it was (review #1003, nit 2).
func TestStagedFinishWithAnotherJobsStagingFolderIsRefused(t *testing.T) {
	e, _, a, jobID, libPath, _, _ := stagedSetup(t)
	other, err := safety.StageIn(libPath, filepath.Join(libPath, "one.mkv"), jobID+100)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other.Path, []byte("another job's run"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := safety.Identify(other.Path)
	if err != nil {
		t.Fatal(err)
	}
	e.commit = func(context.Context, flow.CommitInput) flow.Result {
		t.Error("the server committed a report that named another job's staging folder")
		return flow.Result{}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: ident.Size,
			Staged: &remote.StagedRun{Folder: other.Folder, Path: other.Path, Name: "one.mkv", Ident: ident,
				SizeBefore: 1000, SizeAfter: ident.Size}},
	})
	if rec.Code != http.StatusBadRequest || !jsonHas(rec, `"staged"`) {
		t.Fatalf("finish = %d %s; want 400 naming the staged report", rec.Code, rec.Body)
	}
	if got, err := os.ReadFile(other.Path); err != nil || string(got) != "another job's run" {
		t.Errorf("the other job's file = %q, %v; want it untouched", got, err)
	}
	if _, err := os.Lstat(other.Folder); err != nil {
		t.Errorf("the other job's staging folder is gone: %v; a refused report removes nothing", err)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "running" || leaseID != c.Job.LeaseID || tries != 0 || at == nil ||
		!at.Equal(e.clock.Now().Add(remote.LeaseFor)) {
		t.Errorf("the job after a refused report = %s, lease %q until %v, %d tries; want it untouched",
			state, leaseID, at, tries)
	}
}

// TestStagedFinishWithALinkInPlaceOfTheRunIsRefused: the commit renames the staged file into place, so what it takes
// must be the run's own regular file. A link would be the link that was placed, pointing wherever the machine chose:
// it is a bad request, the commit never runs and the link is left where it was (review #1003, nit 3).
func TestStagedFinishWithALinkInPlaceOfTheRunIsRefused(t *testing.T) {
	e, _, a, jobID, _, folder, _ := stagedSetup(t)
	stagedPath := filepath.Join(folder, "out.mkv")
	target := filepath.Join(t.TempDir(), "elsewhere.mkv")
	if err := os.WriteFile(target, []byte("not the run"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(stagedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, stagedPath); err != nil {
		t.Fatal(err)
	}
	e.commit = func(context.Context, flow.CommitInput) flow.Result {
		t.Error("the server committed a link in place of the run's own file")
		return flow.Result{}
	}
	e.ready()
	c := claimed(t, claimAs(t, e, a.Token))
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID,
		Result: remote.Result{Verdict: "done", Outcome: "smaller", SizeBefore: 1000, SizeAfter: 7,
			Staged: &remote.StagedRun{Folder: folder, Path: stagedPath, Name: "one.mkv", SizeBefore: 1000, SizeAfter: 7}},
	})
	if rec.Code != http.StatusBadRequest || !jsonHas(rec, `"staged"`) {
		t.Fatalf("finish = %d %s; want 400 naming the staged report", rec.Code, rec.Body)
	}
	if info, err := os.Lstat(stagedPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the staged link = %v, %v; want it left where it was", info, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "not the run" {
		t.Errorf("the link's target = %q, %v; want it untouched", got, err)
	}
	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "running" || leaseID != c.Job.LeaseID || tries != 0 || at == nil ||
		!at.Equal(e.clock.Now().Add(remote.LeaseFor)) {
		t.Errorf("the job after a refused report = %s, lease %q until %v, %d tries; want it untouched",
			state, leaseID, at, tries)
	}
}

// indexOf is the position of s in list, or -1.
func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}
