// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"context"
	"os"
	"path/filepath"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// CommitInput is a stage-only run's report with the file it was made from, in the server's own paths. The server
// commits the staged file with its own safety: it is the only place an original may be replaced (L-REM-3).
type CommitInput struct {
	// RunInput names the job, the original and the revision. Flow is not used: the server reads its own stored
	// revision, so a flow the worker sent can never decide how a file is replaced.
	RunInput
	Staged StagedRun
}

// StagedRun is what a stage-only run left on the folder both machines see, as the paired machine reported it. The
// paths are the server's own view; the identities are what that machine read.
type StagedRun struct {
	Folder     string
	Path       string
	Name       string // the name the new file takes beside the original
	Ident      safety.Ident
	Sidecars   []StagedPart
	SizeBefore int64
	SizeAfter  int64
}

// StagedPart is one extracted subtitle a run staged: the name part it takes beside the new file, and its identity.
type StagedPart struct {
	Part  string
	Ident safety.Ident
}

// Commit finishes a stage-only run on the server: it re-stats and re-identifies the staged file the paired machine
// reported, applies the size rule, and places or swaps it through the same safety code a run uses. The worker's own
// result check decided what it reported; this process trusts that check and re-checks only identity (proposal §3,
// mounted). A staged file that changed since the machine read it is refused and the original is left untouched.
func Commit(ctx context.Context, in CommitInput, env Env) Result {
	in.RunInput.Flow = nil
	e := &engine{in: in.RunInput, env: env}
	return e.commit(ctx, in.Staged)
}

func (e *engine) commit(ctx context.Context, w StagedRun) Result {
	keep := false
	// The staging folder is this process's to remove once nothing will commit from it; a file that was placed has
	// already left it.
	defer func() {
		if !keep {
			os.RemoveAll(w.Folder)
		}
	}()

	// The share, as the server sees it: nothing is placed on a mount that has gone. The staging is on that mount,
	// so it is left for the next attempt to sweep rather than removed across a dead one.
	if res := e.shareDropped(ctx); res.Outcome != "" {
		keep = true
		return res
	}

	// The file the paired machine described, read again here. Its size, mtime and sample hash are the identity the
	// live replace code uses; the file id is not compared, so a file moved on the shared folder still matches.
	got, err := safety.Identify(w.Path)
	if err != nil {
		return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "staged.gone",
			Message: "The new file is no longer there, so the original was kept."}
	}
	if !sameIdentity(got, w.Ident) {
		return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "staged.changed",
			Message: "The new file changed after it was made, so the original was kept."}
	}
	for k, part := range w.Sidecars {
		id, err := safety.Identify(encode.StagedSidecar(w.Folder, k))
		if err != nil {
			return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "subtitle.not_saved",
				Message: "A subtitle could not be saved as a separate file, so the original was kept."}
		}
		if !sameIdentity(id, part.Ident) {
			return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "staged.changed",
				Message: "A subtitle file changed after it was made, so the original was kept."}
		}
	}

	// The size rule is the server's: the machine measured the file, and this process measures it again.
	if got.Size >= e.in.Size {
		return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, SizeAfter: got.Size,
			Reason: "size.not_smaller", Message: "The new file is not smaller, so the original was kept."}
	}

	// The revision the job ran, read here: it decides whether step 8 replaces the original or writes beside it.
	rev, err := e.revision(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return cancelled()
		}
		return fatal("invalid_flow", err.Error(), "", NextOpenWorkflow)
	}
	e.replace = saveReplaces(rev.Flow)

	staged, err := safety.Adopt(w.Folder, w.Path)
	if err != nil {
		return fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	// The staging folder sits beside the destination, so the file takes the name the machine chose in the same
	// folder. The server checked that folder is inside the library before it got here.
	plan := encode.Plan{Output: filepath.Join(filepath.Dir(w.Folder), w.Name), SidecarDir: w.Folder}
	extracts := make([]encode.StreamPlan, len(w.Sidecars))
	for k := range w.Sidecars {
		extracts[k].Part = w.Sidecars[k].Part
	}
	e.size(e.in.Size, got.Size)
	res := e.putInPlace(ctx, plan, extracts, staged, got.Size, new(bool))
	return res
}

// sameIdentity says the file at hand is the one the paired machine read: the same size, mtime and sample hash.
// The file id is left out on purpose: the same file seen through two mounts need not have the same inode.
func sameIdentity(got, want safety.Ident) bool {
	return got.Size == want.Size && got.MTime == want.MTime && got.Hash == want.Hash
}

// stagedReport reads the file and subtitles a stage-only run left, for the server to check before it commits them.
func (e *engine) stagedReport(staged safety.Staged, plan encode.Plan, extracts []encode.StreamPlan) (*StagedRun, Result) {
	ident, err := safety.Identify(staged.Path)
	if err != nil {
		return nil, fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	report := &StagedRun{
		Folder: staged.Folder, Path: staged.Path, Name: filepath.Base(plan.Output),
		Ident: ident, SizeBefore: e.in.Size, SizeAfter: ident.Size,
	}
	for k := range extracts {
		id, err := safety.Identify(encode.StagedSidecar(plan.SidecarDir, k))
		if err != nil {
			return nil, fatal("subtitle.not_saved", err.Error(), "save", NextRetry)
		}
		report.Sidecars = append(report.Sidecars, StagedPart{Part: extracts[k].Part, Ident: id})
	}
	return report, Result{}
}
