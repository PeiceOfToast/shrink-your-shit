// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	// NoMount says the staged file came over the wire, because the machine does not see the library's disk
	// (proposal §3, "No mount"). There is no identity the machine could have read on this disk, so the commit
	// re-runs the run's result check on the uploaded file against the server's own probe and plan before it
	// places anything, then commits as a mounted report does.
	NoMount bool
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
	return e.commit(ctx, in)
}

func (e *engine) commit(ctx context.Context, in CommitInput) Result {
	w := in.Staged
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

	var got safety.Ident
	var plan encode.Plan
	var extracts []encode.StreamPlan
	if in.NoMount {
		var res Result
		if plan, extracts, got, res = e.checkUploaded(ctx, w); res.Outcome != "" {
			return res
		}
	} else {
		// The file the paired machine described, read again here. Its size, mtime and sample hash are the identity
		// the live replace code uses; the file id is not compared, so a file moved on the shared folder still
		// matches.
		var err error
		got, err = safety.Identify(w.Path)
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

		// The revision the job ran, read here: it decides whether step 8 replaces the original or writes beside it.
		rev, err := e.revision(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return cancelled()
			}
			return fatal("invalid_flow", err.Error(), "", NextOpenWorkflow)
		}
		e.setSaveMode(rev.Flow)

		// The size rule is the server's: the machine measured the file, and this process measures it again. It is
		// read after the save mode, so a replace-anyway workflow is not refused here.
		if e.notSmaller(got.Size) {
			return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, SizeAfter: got.Size,
				Reason: "size.not_smaller", Message: "The new file is not smaller, so the original was kept."}
		}

		// The staging folder sits beside the destination, so the file takes the name the machine chose in the same
		// folder. The server checked that folder is inside the library before it got here.
		plan = encode.Plan{Output: filepath.Join(filepath.Dir(w.Folder), w.Name), SidecarDir: w.Folder}
		extracts = make([]encode.StreamPlan, len(w.Sidecars))
		for k := range w.Sidecars {
			extracts[k].Part = w.Sidecars[k].Part
		}
	}

	staged, err := safety.Adopt(w.Folder, w.Path)
	if err != nil {
		return fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	e.size(e.in.Size, got.Size)
	res := e.putInPlace(ctx, plan, extracts, staged, got.Size, new(bool))
	return res
}

// uploadedEncoderProbeTimeout bounds the encoder lookup on an uploaded file. A probe of a small container is quick; a
// file that hangs the probe must not hang the check.
const uploadedEncoderProbeTimeout = 30 * time.Second

// uploadedEncoder is the encoder named in the uploaded file's own ENCODER tag, or "" when the file has none or cannot be
// probed. It returns an error only when the run itself was cancelled.
func (e *engine) uploadedEncoder(ctx context.Context, path string) (string, error) {
	pctx, cancel := context.WithTimeout(ctx, uploadedEncoderProbeTimeout)
	defer cancel()
	info, err := e.env.Media.Probe(pctx, path)
	if err != nil {
		return "", ctx.Err()
	}
	for _, v := range info.Video {
		if !v.AttachedPicture {
			return encoderFromTag(v.Encoder), nil
		}
	}
	return "", nil
}

// encoderFromTag turns an ENCODER tag into the encoder's name. Some muxers write the library version before it
// ("Lavc60.3.100 hevc_qsv"), so the name is the last word, in lower case (libx265, hevc_qsv).
func encoderFromTag(tag string) string {
	fields := strings.Fields(tag)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(fields[len(fields)-1])
}

// checkUploaded re-runs a run's result check on a file that came over the wire (proposal §3, "No mount"). This
// process probes the original from its own disk and plans the stored revision against it, then verifies the
// uploaded file with the same safety check a local run uses, expects the subtitle files the plan names, and applies
// the size rule. The upload has no identity the machine could have read here, so this check stands in for it.
func (e *engine) checkUploaded(ctx context.Context, w StagedRun) (encode.Plan, []encode.StreamPlan, safety.Ident, Result) {
	fail := func(res Result) (encode.Plan, []encode.StreamPlan, safety.Ident, Result) {
		return encode.Plan{}, nil, safety.Ident{}, res
	}
	info, res := e.probeSource(ctx)
	if res.Outcome != "" {
		return fail(res)
	}
	rev, err := e.revision(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return fail(cancelled())
		}
		return fail(fatal("invalid_flow", err.Error(), "", NextOpenWorkflow))
	}
	e.setSaveMode(rev.Flow)
	decisions, plan, err := PlanFile(rev, info, e.env)
	if err != nil {
		if ctx.Err() != nil {
			return fail(cancelled())
		}
		return fail(fatal("invalid_flow", err.Error(), "", NextOpenWorkflow))
	}
	if !decisions.Work() {
		labels := make([]string, 0, len(decisions.Steps))
		for _, s := range decisions.Steps {
			labels = append(labels, s.Decision.Label)
		}
		return fail(skip("flow.nothing", strings.Join(labels, "; ")))
	}
	want, err := e.verifyWant(plan, info)
	if err != nil {
		return fail(fatal("encode.plan_failed", err.Error(), "save", NextFixWorkflow))
	}
	if want.Video.Compare && want.Video.Encoder == "" {
		// This fresh engine did not run the encode, so the encoder that wrote the upload is read from the file. The
		// lookup is best effort: a file that cannot be probed leaves the encoder unknown, and Verify keeps its own
		// refusal and unavailable split. Only a cancelled run stops here.
		enc, err := e.uploadedEncoder(ctx, w.Path)
		if err != nil {
			return fail(cancelled())
		}
		want.Video.Encoder = enc
	}
	verdict, err := e.env.Safety.Verify(ctx, e.env.Media, e.env.SafetyLog,
		safety.Staged{Folder: w.Folder, Path: w.Path}, info, want, safety.DefaultVerifyTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return fail(cancelled())
		}
		// A check that could not run is not a no: the file may be fine (L-SAFE-1).
		return fail(Result{Outcome: OutcomeMayPass, Reason: "check.unavailable",
			Message: fmt.Sprintf("The new file could not be checked: %v", err), SizeBefore: e.in.Size,
			NextAction: NextTriedAgain})
	}
	if !verdict.OK {
		return fail(Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: verdict.Code,
			Message: verdict.Message, NextAction: verdict.NextAction})
	}
	extracts, err := encode.Extracts(plan, info)
	if err != nil {
		return fail(fatal("encode.plan_failed", err.Error(), e.encodeOwner(decisions), NextFixWorkflow))
	}
	// Each subtitle the plan names as a file was uploaded, and is not empty.
	for k := range extracts {
		st, err := os.Lstat(encode.StagedSidecar(w.Folder, k))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return fail(Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "subtitle.not_saved",
				Message: "A subtitle could not be saved as a separate file, so the original was kept."})
		}
	}
	got, err := safety.Identify(w.Path)
	if err != nil {
		return fail(Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "staged.gone",
			Message: "The new file is no longer there, so the original was kept."})
	}
	if e.notSmaller(got.Size) {
		return fail(Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, SizeAfter: got.Size,
			Reason: "size.not_smaller", Message: "The new file is not smaller, so the original was kept."})
	}
	plan.Output = filepath.Join(filepath.Dir(w.Folder), w.Name)
	plan.SidecarDir = w.Folder
	return plan, extracts, got, Result{}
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
