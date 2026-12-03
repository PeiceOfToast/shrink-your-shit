// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// runClaimed is the flow engine on this machine: it checks the file and stages the new one beside it, and the server
// commits what it leaves. Nothing here places, renames or replaces anything, so a paired machine cannot touch an
// original (L-REM-3). pick is the card picker for the family the lease named; nil runs on the processor.
func RunJob(ctx context.Context, job ClaimedJob, emit func(Event)) Result {
	return runMounted(ctx, job, emit, nil, nil)
}

// runMounted is RunJob with the running encode's position going to watch when it is not nil, and with pick as the card
// picker for the family the lease named.
func runMounted(ctx context.Context, job ClaimedJob, emit func(Event), watch *progressWatch, pick func(flow.Want) (flow.Attempt, error)) Result {
	return runMountedWith(ctx, job, emit, watch, pick, nil, flow.Run)
}

// runMountedWith runs a mounted job's flow through run: the engine, or a test's own that sees the env the job is given.
func runMountedWith(ctx context.Context, job ClaimedJob, emit func(Event), watch *progressWatch, pick func(flow.Want) (flow.Attempt, error), gpuSlots func(encode.Family) int, run FlowRunFunc) Result {
	id, ok := jobIDOf(job)
	if !ok {
		return cannotRead
	}
	f := job.Workflow.Flow
	in := flow.RunInput{
		JobID: id, Attempt: job.Attempt, LibraryID: job.Library.ID,
		WorkflowID: job.Workflow.ID, Revision: job.Workflow.Revision,
		LibraryRoot: job.Library.WorkerPath, Source: job.Path,
		Size: job.Size, MTime: time.Unix(0, job.MTime).UTC(), FileID: job.FileID,
		Flow: &f, StageOnly: true,
	}
	return ResultOf(run(ctx, in, runEnv(emit, watch, pick, gpuSlots)))
}

// runJob is this machine's own run of a job: a job whose file it can see goes to the flow engine, and one from a
// library it does not see comes over the wire first. The running encode's position goes to the watch the renew
// carries.
func (c *Client) runJob(ctx context.Context, job ClaimedJob, emit func(Event)) Result {
	if noMount(job) {
		return c.runTransfer(ctx, job, emit, &c.watch)
	}
	return runMountedWith(ctx, job, emit, &c.watch, c.pick(job.Family), c.gpuSlots, c.flowRun)
}

// pick is the engine's card picker for the family the lease named (the encoders API doc): the rungs that family's
// tests allow on this machine. The processor, or a server that names no family, leaves the picker nil.
func (c *Client) pick(family string) func(flow.Want) (flow.Attempt, error) {
	if family == "" || family == string(encode.FamilyCPU) || c.Answer == nil {
		return nil
	}
	return func(want flow.Want) (flow.Attempt, error) {
		ans, ok := c.Answer()
		if !ok {
			return flow.Attempt{Reason: "the graphics card has not been tested yet"}, nil
		}
		want.Family = encode.Family(family)
		return flow.PickFromAnswer(ans, want, nil), nil
	}
}

// FlowRunFunc runs a stage-only flow on this machine: the engine, or a test's own.
type FlowRunFunc func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result

// cannotRead is the result for a job the server named in a way this machine cannot read.
var cannotRead = Result{Verdict: string(jobs.VerdictFail), Reason: "the server named a job this machine cannot read",
	Code: "worker.build_failed", FailedStep: "worker"}

// jobIDOf is the job's id as the flow engine takes it.
func jobIDOf(job ClaimedJob) (int64, bool) {
	id, err := strconv.ParseInt(job.ID, 10, 64)
	return id, err == nil
}

// runEnv is the flow engine's surroundings on a paired machine: the real media tools and safety code, and the job's
// log carried by emit. With a watch, each encode's position is reported while that encode runs, and cleared when it
// ends.
func runEnv(emit func(Event), watch *progressWatch, pick func(flow.Want) (flow.Attempt, error), gpuSlots func(encode.Family) int) flow.Env {
	funcs := media.MediaFuncs{ProbeFunc: media.Probe, RunFunc: media.Run, CaptureFunc: media.Capture}
	if gpuSlots == nil {
		gpuSlots = onePlace
	}
	env := flow.Env{
		Media:  funcs,
		Safety: flow.RealSafety{}, Pick: pick,
		Bus: emitter(emit),
		Now: time.Now, Sleep: time.Sleep,
		GPUSlots: gpuSlots,
	}
	if watch != nil {
		env.Progress = watch.block
		env.Media = media.MediaFuncs{ProbeFunc: media.Probe, CaptureFunc: media.Capture,
			RunFunc: func(ctx context.Context, argv []string, onProgress func(media.Progress)) (media.Result, error) {
				res, err := media.Run(ctx, argv, onProgress)
				watch.clear()
				return res, err
			}}
	}
	return env
}

// onePlace is the card family's slots when the server named none: one place per family, never no limit (a -1 would
// let two jobs on one card both run).
func onePlace(encode.Family) int { return 1 }

// gpuSlots is the card family's places as the server last named them in a hello answer. A family the answer does not
// name, or an answer with no familySlots (an older server), gets one place.
func (c *Client) gpuSlots(family encode.Family) int {
	c.slotsMu.Lock()
	defer c.slotsMu.Unlock()
	if n, ok := c.slots[family]; ok {
		return n
	}
	return 1
}

// noMount says whether a claimed job's file is not on this machine's disks: the claim carries the two calls that
// move the bytes instead of a path (proposal §3, "No mount").
func noMount(job ClaimedJob) bool { return job.Transfer != nil && job.Path == "" }

// runTransfer is a no-mount job on this machine: the original comes over the wire into the lease's work folder, the
// flow runs there, and what it made goes back the same way for the server to check and commit. The report names the
// file only: a machine that does not see the library names no folder in it (proposal §3, "No mount").
func (c *Client) runTransfer(ctx context.Context, job ClaimedJob, emit func(Event), watch *progressWatch) Result {
	id, ok := jobIDOf(job)
	if !ok {
		return cannotRead
	}
	if !IsLeaseID(job.LeaseID) || !plainName(job.Name) {
		return Result{Verdict: string(jobs.VerdictFail), Code: "worker.build_failed",
			Reason: "The server named a job this machine cannot lay out, so nothing was run.", FailedStep: "worker"}
	}
	// The lease names the folder: two runs on this machine never share one, and a run that died leaves the folder
	// for a start to sweep. Everything of this run is inside it, so it goes whole.
	dir := filepath.Join(c.workDir(), job.LeaseID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{Verdict: string(jobs.VerdictFail), Code: "worker.work_failed",
			Reason:     "The work folder could not be made (" + err.Error() + "), so nothing was run.",
			FailedStep: "worker"}
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, job.Name)
	if err := c.download(ctx, job, source); err != nil {
		// A stop or a lost lease: nothing is reported and the lease puts the job back. A server that did not
		// answer is the same: the work is still the queue's. A refusal that will not change is reported as a
		// failure, so the job ends instead of going round for ever (review2-rw4, item 1).
		return transferResult(job, err, "download", emit)
	}
	st, err := os.Stat(source)
	if err != nil {
		return Result{Verdict: string(jobs.VerdictFail), Code: "worker.work_failed",
			Reason: "The downloaded file could not be read (" + err.Error() + "), so nothing was run.", FailedStep: "worker"}
	}
	f := job.Workflow.Flow
	in := flow.RunInput{
		JobID: id, Attempt: job.Attempt, LibraryID: job.Library.ID,
		WorkflowID: job.Workflow.ID, Revision: job.Workflow.Revision,
		// The download is this machine's copy of the original, and no scan recorded it here: its size is what was
		// just read, and there is no time or file id of this disk to check it against.
		LibraryRoot: dir, Source: source, Size: st.Size(),
		Flow: &f, StageOnly: true, StageBase: dir,
	}
	res := c.flowRun(ctx, in, runEnv(emit, watch, c.pick(job.Family), c.gpuSlots))
	wire := ResultOf(res)
	// bigger_replaced is accepted here for the day a stage-only run can report one. Today the stage-only flow returns
	// smaller before the size rule, so this branch is not reached by a remote run (the server's commit makes that call).
	if (res.Outcome != flow.OutcomeSmaller && res.Outcome != flow.OutcomeBiggerReplaced) || res.Staged == nil {
		return wire
	}
	// The file first, then its subtitles: the server checks each part the plan names, and an upload that does not
	// get there leaves the job to its lease.
	if err := c.uploadPart(ctx, job, res.Staged.Path, "video", 0); err != nil {
		return transferResult(job, err, "upload", emit)
	}
	for k := range res.Staged.Sidecars {
		if err := c.uploadPart(ctx, job, sidecarPath(res.Staged, k), "sub", k); err != nil {
			return transferResult(job, err, "upload", emit)
		}
	}
	// What goes back is the name the server's commit places and the parts to check; the folders are this
	// machine's own and mean nothing on the server.
	out := &StagedRun{Name: res.Staged.Name, SizeBefore: res.Staged.SizeBefore, SizeAfter: res.Staged.SizeAfter}
	for _, part := range res.Staged.Sidecars {
		out.Sidecars = append(out.Sidecars, StagedPart{Part: part.Part, Ident: part.Ident})
	}
	wire.Staged = out
	return wire
}

// flowRun runs the flow on this machine: the client's own run for a test, and the engine otherwise.
func (c *Client) flowRun(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result {
	if c.FlowRun != nil {
		return c.FlowRun(ctx, in, env)
	}
	return flow.Run(ctx, in, env)
}

// sidecarPath is where the run staged one subtitle file.
func sidecarPath(staged *flow.StagedRun, k int) string {
	return encode.StagedSidecar(staged.Folder, k)
}

// transferResult is what a run reports when a part did not get to the server, or the original did not come down.
// A part past the room kept for it is a result that is not smaller, so the original is kept and the job ends; a lease
// that went, or a server that did not answer, is not reported, and the lease puts the job back. A refusal that will
// not change (a permanent 4xx: the server will answer the same on every try) fails the job with a stored code, so it
// ends rather than requeueing for ever (review2-rw4, item 1).
func transferResult(job ClaimedJob, err error, kind string, emit func(Event)) Result {
	var changed *changedError
	var refused *transferError
	switch {
	case errors.As(err, &refused) && refused.Code == "too_large":
		if emit != nil {
			emit(Event{Level: string(events.LevelWarn), Kind: string(events.KindWarning), Message: refused.Message})
		}
		return Result{Verdict: string(jobs.VerdictDone), Outcome: string(flow.OutcomeBiggerKept),
			Code: "upload.too_large", Reason: refused.Message, SizeBefore: job.Size}
	case errors.Is(err, ErrLeaseGone):
		return Result{}
	case errors.As(err, &changed):
		return Result{Verdict: string(jobs.VerdictFail), Code: "download.changed", FailedStep: "worker",
			Reason: fmt.Sprintf("The original changed since the library was scanned: the server has %d bytes, the scan recorded %d. Scan the library again, then run the job again.", changed.Have, changed.Want)}
	case errors.As(err, &refused) && refused.permanent():
		return Result{Verdict: string(jobs.VerdictFail), Code: kind + ".refused",
			Reason: refusedSentence(refused, kind), FailedStep: "worker"}
	}
	return Result{}
}

// refusedSentence is a permanent refusal in the person's words: the server's own when it gave one.
func refusedSentence(e *transferError, kind string) string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("The server refused the %s (%d).", kind, e.Status)
}

// plainName says whether s is a plain file name: a downloaded original is laid out by its name alone, so anything
// with a folder in it never reaches a path.
func plainName(s string) bool {
	return s != "" && s == filepath.Base(s) && s != "." && s != ".." && !strings.ContainsAny(s, `/\`)
}

// ResultOf is the wire result for a run on this machine. A requeue and a stop carry no verdict: the machine reports
// nothing for them, and the lease running out puts the file back without counting a try, as the local worker does.
func ResultOf(res flow.Result) Result {
	out := Result{
		Code: res.Reason, FailedStep: res.FailedStep, NextAction: res.NextAction,
		SizeBefore: res.SizeBefore, SizeAfter: res.SizeAfter, OutputPath: res.OutputPath,
	}
	// Only a done run has an outcome, as the local worker stores it (worker/settle.go): the flow code of a skip,
	// a failure or a stop stays out of jobs.outcome, and the job's state names it.
	switch res.Outcome {
	case flow.OutcomeSmaller, flow.OutcomeBiggerReplaced:
		out.Outcome = string(res.Outcome)
		out.Verdict = string(jobs.VerdictDone)
		if res.Staged != nil {
			out.Staged = stagedWire(res.Staged)
		}
	case flow.OutcomeBiggerKept:
		out.Outcome = string(res.Outcome)
		out.Verdict = string(jobs.VerdictDone)
		// A check or subtitle that kept the original (no new size) says why in its message, which is the reason the
		// local worker stores (worker/settle.go) and the job's decision line shows. A size-rule keep has a size and
		// keeps its reason out of the record, as before.
		if res.SizeAfter == 0 {
			out.Reason = res.Message
		}
	case flow.OutcomeSkip:
		out.Verdict, out.SkipReason, out.Reason = string(jobs.VerdictSkip), res.Reason, res.Message
	case flow.OutcomeMayPass:
		out.Verdict, out.Reason = string(jobs.VerdictRetry), firstOf(res.Message, res.Reason)
	case flow.OutcomeFatal:
		out.Verdict, out.Reason = string(jobs.VerdictFail), firstOf(res.Message, res.Reason)
	}
	return out
}

// stagedWire is the report the server commits from.
func stagedWire(s *flow.StagedRun) *StagedRun {
	w := &StagedRun{
		Folder: s.Folder, Path: s.Path, Name: s.Name, Ident: s.Ident,
		SizeBefore: s.SizeBefore, SizeAfter: s.SizeAfter,
	}
	for _, part := range s.Sidecars {
		w.Sidecars = append(w.Sidecars, StagedPart{Part: part.Part, Ident: part.Ident})
	}
	return w
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// emitter turns a run's events into the lines the wire carries.
func emitter(emit func(Event)) flowEmitter { return flowEmitter(emit) }

type flowEmitter func(Event)

// flowEmitter is a flow.Emitter: every line a run writes becomes a wire event, with the kind and step it carries
// so the server can lay a remote job's log and steps out as a local run's (review #1003, 2).
func (f flowEmitter) Emit(e events.Event) error {
	if f != nil {
		out := Event{
			TS: e.TS, Level: string(e.Level), Kind: string(e.Kind), Code: e.Code, Message: e.Message,
			StepID: e.StepID, StepType: e.StepType, StepName: e.StepName, StepIndex: e.StepIndex,
			Port: e.Port, PortLabel: e.PortLabel, DurationMS: e.DurationMS, Progress: e.Progress,
		}
		// A probe's summary is what the job page's Before and after table is built from. It is the only line whose
		// data the server needs, so it is the only one sent.
		if e.Kind == events.KindProbe {
			out.Data = e.Data
		}
		f(out)
	}
	return nil
}
