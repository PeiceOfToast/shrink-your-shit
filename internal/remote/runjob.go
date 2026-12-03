// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// RunJob is the flow engine on this machine: it checks the file and stages the new one beside it, and the server
// commits what it leaves. Nothing here places, renames or replaces anything, so a paired machine cannot touch an
// original (L-REM-3).
func RunJob(ctx context.Context, job ClaimedJob, emit func(Event)) Result {
	id, err := strconv.ParseInt(job.ID, 10, 64)
	if err != nil {
		return Result{Verdict: string(jobs.VerdictFail), Reason: "the server named a job this machine cannot read",
			Code: "worker.build_failed", FailedStep: "worker"}
	}
	f := job.Workflow.Flow
	in := flow.RunInput{
		JobID: id, Attempt: job.Attempt, LibraryID: job.Library.ID,
		WorkflowID: job.Workflow.ID, Revision: job.Workflow.Revision,
		LibraryRoot: job.Library.WorkerPath, Source: job.Path,
		Size: job.Size, MTime: time.Unix(0, job.MTime).UTC(), FileID: job.FileID,
		Flow: &f, StageOnly: true,
	}
	env := flow.Env{
		Media:  media.MediaFuncs{ProbeFunc: media.Probe, RunFunc: media.Run, CaptureFunc: media.Capture},
		Safety: flow.RealSafety{},
		Bus:    emitter(emit),
		Now:    time.Now, Sleep: time.Sleep,
	}
	return resultOf(flow.Run(ctx, in, env))
}

// resultOf is the wire result for a run on this machine. A requeue and a stop carry no verdict: the machine reports
// nothing for them, and the lease running out puts the file back without counting a try, as the local worker does.
func resultOf(res flow.Result) Result {
	out := Result{
		Code: res.Reason, FailedStep: res.FailedStep, NextAction: res.NextAction,
		SizeBefore: res.SizeBefore, SizeAfter: res.SizeAfter, OutputPath: res.OutputPath,
	}
	// Only a done run has an outcome, as the local worker stores it (worker/settle.go): the flow code of a skip,
	// a failure or a stop stays out of jobs.outcome, and the job's state names it.
	switch res.Outcome {
	case flow.OutcomeSmaller:
		out.Outcome = string(res.Outcome)
		out.Verdict = string(jobs.VerdictDone)
		if res.Staged != nil {
			out.Staged = stagedWire(res.Staged)
		}
	case flow.OutcomeBiggerKept:
		out.Outcome = string(res.Outcome)
		out.Verdict = string(jobs.VerdictDone)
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
		f(Event{
			TS: e.TS, Level: string(e.Level), Kind: string(e.Kind), Code: e.Code, Message: e.Message,
			StepID: e.StepID, StepType: e.StepType, StepName: e.StepName, StepIndex: e.StepIndex,
			Port: e.Port, PortLabel: e.PortLabel, DurationMS: e.DurationMS, Progress: e.Progress,
		})
	}
	return nil
}
