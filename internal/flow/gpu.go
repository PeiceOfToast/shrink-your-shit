// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// stopNextAction is what the failure card tells the person when a step is set to stop rather than
// use the processor: the setting, or a retry, is the way forward.
const stopNextAction = "Change the step to use the processor, or retry it from Jobs."

// ProcessorPick is the picker for an attempt that runs only on the processor: the processor encoder
// for the codec, software decode. A worker without a card detector leaves Env.Pick nil, which is the
// same answer.
func ProcessorPick(want Want) (Attempt, error) {
	rung, err := processorRung(want.Codec)
	if err != nil {
		return Attempt{}, err
	}
	return Attempt{Rungs: []encode.Rung{rung}}, nil
}

// processorRung is the processor encoder for a codec.
func processorRung(codec encode.Codec) (encode.Rung, error) {
	encoder, ok := encode.CPUEncoder(codec)
	if !ok {
		return encode.Rung{}, fmt.Errorf("no processor encoder for %s", codec)
	}
	return encode.Rung{Encoder: encoder, Family: encode.FamilyCPU, Decode: encode.DecodeSoftware}, nil
}

// convert runs one file's encode down the ladder (L-HW-5): the picker's card rungs in order, then
// the processor unless the step stops first. A card rung that fails on the encoder's account hands
// the staged file — truncated, never removed — to the next rung, and the ladder never goes back up.
// An empty Result is a file the last rung wrote.
func (e *engine) convert(ctx context.Context, plan encode.Plan, info media.Info, d Decisions, staged safety.Staged) Result {
	want := wantFor(plan, info)
	useGpu, ifFails := gpuChoice(d)
	// ifGpuFails is about a card that could not do the file; with useGpu off there is no card in
	// the attempt to stop.
	// A video nothing re-encodes (the step found it already in the target) is copied: no encoder is looked up, no card
	// is asked, and the stop setting has nothing to refuse.
	encoding := plan.Video.Codec != "" && plan.Video.Codec != encode.CodecCopy
	stop := encoding && useGpu && ifFails == "stop"

	var card Attempt
	picked := encoding && useGpu && e.env.Pick != nil
	if picked {
		got, err := e.env.Pick(want)
		if err != nil {
			return fatal("encoder.unavailable", err.Error(), "", NextEncoder)
		}
		card = got
	}
	if !picked && stop {
		// No picker is the same answer as a picker that found no card: there is no card here for
		// this step, and it stops rather than convert on the processor (L-HW-9).
		return Result{
			Outcome: OutcomeFatal, Reason: "encode.gpu_unavailable",
			Message: noCardLine("no graphics card detector is running"), FailedStep: e.encodeOwner(d),
			NextAction: stopNextAction,
		}
	}
	if picked && len(card.Rungs) == 0 {
		// L-HW-9: the processor converts the file, and the log says why no card took it.
		if note := processorNote(card.Reason); note != "" {
			e.warn(note)
		}
		if stop {
			return Result{
				Outcome: OutcomeFatal, Reason: "encode.gpu_unavailable",
				Message: noCardLine(card.Reason), FailedStep: e.encodeOwner(d),
				NextAction: stopNextAction,
			}
		}
	}
	if picked && len(card.Rungs) > 0 {
		// A card that can take the file does not hide why another was passed over: a family paused after repeated
		// failures is one, and the log says so in pause.go's words, so the person can re-test the encoder.
		for _, why := range card.Skipped {
			e.note(why)
		}
	}

	// L-HW-8: each card family's places are one count for the whole process (the encoders API doc). A job the
	// card's rungs will encode takes one of that family's before the first encode and gives it back when the card
	// is done with it: on every return from here, and before the processor rung when the ladder steps down to it.
	// With the family's setting at 0 the processor converts the file and the log says why, exactly as when no
	// card could take it.
	var giveBack func()
	if family := cardFamily(card.Rungs); family != "" {
		// The family's own places (the encoders API doc): NVENC's two and QSV's one are separate counts.
		limit := -1 // no limit set (a try-on-one-file run, a test): the card takes every job, counted
		if e.env.GPUSlots != nil {
			limit = e.env.GPUSlots(family)
		}
		if limit == 0 {
			e.warn("The " + hw.ProductName(family) + " slots are set to 0, so the processor does the encoding")
			if card.Slot != nil {
				card.Slot.Release()
			}
			card = Attempt{}
			if stop {
				return Result{
					Outcome: OutcomeFatal, Reason: "encode.gpu_unavailable",
					Message:    "The " + strings.ToLower(hw.ProductName(family)) + " slots are set to 0, and this step stops rather than use the processor.",
					FailedStep: e.encodeOwner(d), NextAction: stopNextAction,
				}
			}
		} else {
			// The picker took the place with the choice of family, so the job already holds it; otherwise the job waits
			// for one here (the family was full when it was picked).
			slot := card.Slot
			if slot == nil {
				if limit > 0 && hw.Running(string(family)) >= limit {
					e.warn(fmt.Sprintf("waiting for a %s slot (%d of %d in use)", hw.ProductName(family), hw.Running(string(family)), limit))
				}
				var err error
				slot, err = hw.TakeSlot(ctx, string(family), limit)
				if err != nil {
					if res := ctxStop(ctx); res.Outcome != "" {
						return res
					}
					return fatal("encode.slot_failed", err.Error(), e.encodeOwner(d), NextRetryLog)
				}
			}
			giveBack = slot.Release
			// The picker's line describes what the card will do, so it is said once the place is held: a job
			// whose card has no places must not claim the card first (L-HW-8).
			if card.Line != "" {
				e.note(card.Line)
			}
			defer func() {
				if giveBack != nil {
					giveBack()
				}
			}()
		}
	} else if card.Slot != nil {
		// A held place on no card rung is never used: give it back.
		card.Slot.Release()
	}

	var rungs []encode.Rung
	if encoding {
		rungs = append(rungs, card.Rungs...)
		// The processor rung ends the ladder, unless the step stops first or the picker named it.
		if !stop && !namesProcessor(rungs) {
			cpu, err := processorRung(want.Codec)
			if err != nil {
				return fatal("encoder.unavailable", err.Error(), "", NextEncoder)
			}
			rungs = append(rungs, cpu)
		}
	} else {
		// Copying the video: Build writes -c:v copy, so the rung names no encoder.
		rungs = []encode.Rung{{Family: encode.FamilyCPU, Decode: encode.DecodeSoftware}}
	}
	// A processor-only run says so once, when its ladder is settled.
	if note := encodingNote(rungs); encoding && note != "" {
		e.note(note)
	}

	var run media.Result
	for i, rung := range rungs {
		if giveBack != nil && rung.Family == encode.FamilyCPU {
			// The processor takes over: the place on the card goes back now, not when the processor's
			// encode ends (L-HW-8).
			giveBack()
			giveBack = nil
		}
		built, err := encode.Build(plan, info, rung)
		if err != nil {
			if errors.Is(err, encode.ErrSkip) {
				return skip("encode.skip", err.Error())
			}
			if errors.Is(err, encode.ErrRungNotBuilt) && rung.Family != encode.FamilyCPU {
				// A rung Build refuses is one the card cannot take this plan with; the next rung
				// still converts the file (L-HW-11).
				e.warn(rungNotBuiltNote(rung, err))
				continue
			}
			if errors.Is(err, encode.ErrNotBuiltYet) && rung.Family != encode.FamilyCPU {
				// The picker refuses what it already knows a card cannot do this stage (a set
				// bitrate, L-HW-10); this is the safety net for a refusal that reaches Build any
				// way, so a card rung can never fail the whole job over a flag it has none of.
				e.warn(notBuiltNote(rung, err))
				continue
			}
			return fatal("encode.plan_failed", err.Error(), e.encodeOwner(d), NextFixWorkflow)
		}
		// Build always ends the command with the plan's destination; the run writes the staged file.
		if n := len(built.Argv); n == 0 || built.Argv[n-1] != plan.Output {
			return fatal("encode.plan_failed", "the command does not end in the output path", e.encodeOwner(d), NextFixWorkflow)
		}
		if i > 0 {
			// Truncate, don't remove: the staged file is checked by identity, so every rung writes
			// into the same file (L-HW-5).
			if err := os.Truncate(staged.Path, 0); err != nil && !os.IsNotExist(err) {
				return fatal("save.stage_failed",
					"The partial file could not be cleared for the next try: "+err.Error(), "save", NextDestination)
			}
		}
		// A stream the file type cannot hold is left out of the output, and the note says which and
		// why. Some of this is invisible to the check: Audio copies a track, so the flow's container
		// rule sees "copy" and passes, while the source's own codec is one the file type refuses. The
		// job log shows the plain sentence instead of dropping the track silently.
		for _, note := range built.Notes {
			e.warn(note)
		}
		argv := append([]string{"ffmpeg"}, built.Argv...)
		argv[len(argv)-1] = staged.Path
		// A two-pass encode runs its measuring pass to the end first; the writing pass is the
		// command above. A pass that fails ends the rung like a one-pass encode that fails.
		passes := [][]string{argv}
		if len(built.FirstPass) > 0 {
			passes = [][]string{append([]string{"ffmpeg"}, built.FirstPass...), argv}
		}
		e.encoder = encoderLabel(argv, rung.Vendor)
		e.videoEncoder = rung.Encoder
		for k, pass := range passes {
			e.command(pass)
			if len(passes) > 1 {
				e.pass, e.passes = k+1, len(passes)
			}
			progress, finishProgress := e.progress(info.Format.Duration)
			run, err = e.env.Media.Run(ctx, pass, progress)
			finishProgress()
			e.writeRaw(run)
			if err != nil || ctx.Err() != nil {
				break
			}
		}
		e.pass, e.passes = 0, 0
		if res := ctxStop(ctx); res.Outcome != "" {
			return res
		}
		if err == nil {
			return Result{}
		}

		code := failureCode(run.KeyLines)
		if i+1 < len(rungs) && stepsDown(rung, code) {
			if rungs[i+1].Family == encode.FamilyCPU {
				// L-HW-7: the card's encoder failed and the processor converts the file instead.
				e.warn(fallbackLine(rung, reasonOf(run, err)))
			} else {
				// The full pipeline failed and the card's hybrid rung still converts the file: the
				// processor decodes, the card encodes (L-HW-5).
				e.warn(fullPipelineNote(rung, reasonOf(run, err)))
			}
			continue
		}
		if stop && rung.Family != encode.FamilyCPU && stepsDown(rung, code) {
			// L-HW-5: under ifGpuFails: stop the ladder ends here, with plain words, and the file
			// never reaches the processor rung.
			return Result{
				Outcome: OutcomeFatal, Reason: "encode.gpu_stopped",
				Message: stopLine(rung, reasonOf(run, err)), FailedStep: e.encodeOwner(d),
				NextAction: stopNextAction, KeyLines: run.KeyLines,
			}
		}
		return Result{
			Outcome: OutcomeFatal, Reason: "encode.failed",
			Message: encoderStoppedSentence(e.encodeOwner(d), run.ExitCode), RawMessage: err.Error(),
			FailedStep: e.encodeOwner(d), NextAction: NextRetryLog, KeyLines: run.KeyLines,
		}
	}
	// The ladder always ends in a rung that returns; this is only reachable if every rung was
	// skipped by Build, which leaves nothing that could convert the file.
	return fatal("encoder.unavailable", "no encoder could convert this file", e.encodeOwner(d), NextEncoder)
}

// encoderStoppedSentence is the failure card's sentence when the encoder exited with an error: the
// tool's own words stay in the log (Result.RawMessage), this is what the person reads.
func encoderStoppedSentence(step string, exit int) string {
	word := "file"
	switch step {
	case "video":
		word = "video"
	case "audio":
		word = "audio"
	}
	if exit < 0 {
		// A negative exit is Go's ExitCode for a process killed by a signal (an OOM kill, SIGKILL):
		// the encoder did run, and stopped without an exit code of its own.
		return "The " + word + " encoder stopped unexpectedly (killed)."
	}
	if exit == 0 {
		return "The " + word + " encoder did not run."
	}
	return fmt.Sprintf("The %s encoder stopped unexpectedly (ffmpeg exit %d).", word, exit)
}

// namesProcessor says whether the rungs already end on the processor, so a picker's own processor
// rung is not added twice.
func namesProcessor(rungs []encode.Rung) bool {
	for _, r := range rungs {
		if r.Family == encode.FamilyCPU {
			return true
		}
	}
	return false
}

// cardFamily is the family the attempt's card rungs encode on: the first rung that is not the processor. A
// processor-only attempt (a worker with no detector, a try-on-one-file run) has none, so it takes no place on any
// card (L-HW-8), and "" is returned.
func cardFamily(rungs []encode.Rung) encode.Family {
	for _, r := range rungs {
		if r.Family != encode.FamilyCPU {
			return r.Family
		}
	}
	return ""
}

// gpuChoice is the video step's graphics setting: whether a card may be used and what happens when
// it cannot (page 07's useGpu and ifGpuFails). A flow with no video work, or an older one whose
// detail does not carry the pair, runs on the processor.
func gpuChoice(d Decisions) (useGpu bool, ifFails string) {
	for _, s := range d.Steps {
		if s.ID != "video" || !s.Decision.Work {
			continue
		}
		useGpu, _ = s.Decision.Detail["useGpu"].(bool)
		ifFails, _ = s.Decision.Detail["ifGpuFails"].(string)
		if ifFails == "" {
			ifFails = "cpu"
		}
		return useGpu, ifFails
	}
	return false, "cpu"
}

// wantFor is what this attempt asks of a card (L-HW-9): the codec it writes, whether the output is
// ten bits, whether HDR mastering data must survive, whether it scales, and whether nothing in the
// plan needs the processor's frames (L-HW-11).
func wantFor(plan encode.Plan, info media.Info) Want {
	want := Want{
		Codec:  plan.Video.Codec,
		Scales: plan.Video.Scale != (encode.Scale{}),
	}
	main := info.MainVideo()
	if main == nil {
		return want
	}
	if depth, err := encode.OutputDepth(plan, *main); err == nil && depth >= 10 {
		want.TenBit = true
	}
	// Only a card whose HDR probe passed may keep mastering data (L-HW-9): HDR10's static
	// metadata is what that probe checks.
	want.HDR = encode.HDRKept(plan, *main) && (main.HDR.MasteringDisplay || main.HDR.ContentLight)
	want.FullOK = encode.FullPipelineOK(plan, *main)
	return want
}

// note writes a plain line to the job log.
// encodingNote names the processor when the attempt starts on it: a run whose ladder leads with a card already has the
// picker's line ("Encoding on <card>; ..."), so only a processor-only run needs one.
func encodingNote(rungs []encode.Rung) string {
	if len(rungs) == 0 || rungs[0].Family != encode.FamilyCPU {
		return ""
	}
	return "Encoding on the processor (" + rungs[0].Encoder + ")."
}

func (e *engine) note(message string) {
	e.emit(events.Event{Kind: events.KindNote, Level: events.LevelInfo, Message: message})
}

// rungNotBuiltNote is the log line for a card rung Build refuses: the card cannot run this plan, so
// the next rung converts the file.
func rungNotBuiltNote(rung encode.Rung, err error) string {
	detail := strings.TrimPrefix(err.Error(), encode.ErrRungNotBuilt.Error()+": ")
	return "The graphics card's " + rung.Encoder + " cannot run this file (" + detail + "); the next rung converts it."
}

// notBuiltNote is the log line for a card rung this stage has no flags for yet, such as a set
// bitrate (L-HW-10): the next rung converts the file rather than the job failing.
func notBuiltNote(rung encode.Rung, err error) string {
	detail := strings.TrimPrefix(err.Error(), encode.ErrNotBuiltYet.Error()+": ")
	return "The graphics card's " + rung.Encoder + " cannot do this yet (" + detail + "); the next rung converts it."
}
