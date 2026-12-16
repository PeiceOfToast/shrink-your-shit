// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// Outcome is how a run ended. The worker writes it on the job row (R1-4's words): smaller and
// bigger_kept are successes, skip is a file left alone on purpose, may_pass is a file that could
// not be checked, fatal is something to report, cancelled is a stop, and requeue sends the file
// back to the next scan.
type Outcome string

const (
	OutcomeSmaller    Outcome = "smaller"
	OutcomeBiggerKept Outcome = "bigger_kept"
	// OutcomeBiggerReplaced is a result that is not smaller, which the workflow chose to replace anyway (whenBigger).
	OutcomeBiggerReplaced Outcome = "bigger_replaced"
	OutcomeSkip           Outcome = "skip"
	OutcomeMayPass        Outcome = "may_pass"
	OutcomeFatal          Outcome = "fatal"
	OutcomeCancelled      Outcome = "cancelled"
	OutcomeRequeue        Outcome = "requeue"
)

// ReasonShareDropped is the run's reason when its library's share is no longer mounted: the job
// waits for the share instead of failing (L-SCAN-7). The worker marks the library's share pause and
// requeues the job; it is not a try, and no original was touched.
const ReasonShareDropped = "share.dropped"

// Result is what a run leaves the worker. Outcome is never empty after Run returns; the other
// fields are filled in as far as the run got.
type Result struct {
	Outcome    Outcome
	SizeBefore int64
	SizeAfter  int64
	OutputPath string
	// Reason is a stable code ("check.too_short", "size.not_smaller", "file.gone"); Message is the
	// sentence the job card shows.
	Reason     string
	Message    string
	FailedStep string
	NextAction string
	// RawMessage is what the run's log line says when it differs from Message: a failed encode's
	// ffmpeg output, which the person can read in the log while the card gets Message's sentence.
	RawMessage string
	// KeyLines is ffmpeg's tail when it failed, so the job's failure card can show the lines that
	// matter without reading the raw file.
	KeyLines []string
	// Staged is the file a StageOnly run left for the server to commit, with its identity. It is
	// set only on a finished stage-only run; every other result leaves it nil.
	Staged *StagedRun
}

// RunInput is everything the engine knows before it touches the file: the job it runs for, the
// file as it was scanned, and the revision to run.
type RunInput struct {
	JobID     int64
	Attempt   int
	LibraryID string
	WorkerID  string

	WorkflowID int64
	Revision   int

	// LibraryRoot is the library's folder; Source must be inside it.
	LibraryRoot string
	Source      string
	// OnShare is true when the library's folder is a share's mount; SharePoint is that mount's
	// point ("" for a share nothing was mounted from yet, which is treated as down). A run of a
	// share library checks it before reading and before anything destructive.
	OnShare    bool
	SharePoint string
	// Size, MTime and FileID are what the scan recorded for the file.
	Size   int64
	MTime  time.Time
	FileID string

	// Try is one page's try on one file: Run uses Flow (the flow as the page holds it, no saved
	// revision) and stops after the result check. Nothing is placed, and the staging goes with the
	// run.
	Try  bool
	Flow *Flow
	// StageOnly is a paired machine's run: it stops after the result check like a try, but keeps the
	// staging and returns the staged file and its identity in Result.Staged. The server commits it
	// under its own safety, so no worker ever renames an original (L-REM-3).
	StageOnly bool
	// StageBase is where the private staging folder is made; empty means beside the destination,
	// which is what a job wants. A try sets it to the app's temp folder, so a killed process
	// leaves nothing in the original's folder.
	StageBase string
}

// recheckLook is how long a run waits before looking again at a file that changed since it was
// scanned: long enough for a copy that just ended to settle, short enough not to hold a worker.
const recheckLook = time.Second

// renameSidecar is fsx.RenameNoReplace; a test makes it fail after linking the file, which is the
// portable fallback's one failure.
var renameSidecar = fsx.RenameNoReplace

// chown gives a new file the original's owner and group; a test stands in for a system that refuses.
var chown = os.Lchown

// shareDropped is the share predicate as a run uses it: a share library whose point is no longer a
// live mount, or whose own folder is no longer a real folder inside that mount (the share's server
// can swap the subfolder for a link after the library was added), answers OutcomeRequeue with
// ReasonShareDropped. A local library, a try and a test that sets no ShareDown are never stopped
// here.
func (e *engine) shareDropped(ctx context.Context) Result {
	if !e.in.OnShare || e.env.ShareDown == nil {
		return Result{}
	}
	down := e.env.ShareDown(ctx, e.in.SharePoint)
	if !down && !fsx.FolderInsideWithin(ctx, e.in.SharePoint, e.in.LibraryRoot, 0) {
		// A refused folder never becomes a walk or a write outside the mount: it waits like a share
		// that cannot answer (risk 1).
		down = true
	}
	if !down {
		return Result{}
	}
	return Result{Outcome: OutcomeRequeue, Reason: ReasonShareDropped,
		Message: "The share is not connected, or its folder is no longer the one this library watches, so nothing was changed and the file waits until it is back."}
}

// Run does §7 steps 1-9 for one file and one revision: re-check, probe, plan, encode, check,
// size, place. It writes every event itself, so a job's log is the same whichever step failed,
// and it never touches the source except to read it.
func Run(ctx context.Context, in RunInput, env Env) Result {
	e := &engine{in: in, env: env}
	return e.run(ctx)
}

type engine struct {
	// groupWarned is true once the job log said a new file could not be given the original's group.
	groupWarned bool
	in          RunInput
	env         Env
	started     time.Time
	// planned are the steps the plan decided, in order, whose ends are written when the run's outcome is known (finishSteps).
	planned []pendingStep
	// encoded is true once the encode finished (the file was written), so the work before the save is done.
	encoded bool
	// replace is true when the flow's save step replaces the original (S2-10b).
	replace bool
	// replaceAnyway is true when the save step replaces the original even if the new file is not smaller. Set only with
	// replace.
	replaceAnyway bool
	// trashed are the earlier subtitles of ours a replace moved to the trash, to put back if the swap refuses.
	trashed []trashedSub
	// encoder is the video encoder the run chose for its encode, for the live progress.
	encoder string
	// pass and passes are the pass a two-pass encode is running and how many it makes, for the live
	// progress and its log lines; both are zero outside a two-pass encode.
	pass, passes int
	// videoEncoder is the ffmpeg name of the encoder that wrote the file (hevc_qsv, libx265 ...). The result check
	// picks its picture floor from it (K4); "" when this run did not encode the file.
	videoEncoder string
	// decisions is the plan's answer for this file: the step refs enterStep looks up.
	decisions Decisions
	// cur is the step the run is in now: emit stamps the events written while it is set, so a job's
	// log puts each line under the step it belongs to.
	cur stepMark
	// stepSince is when the current step became the run's; zero when no step is current. stepSpent is
	// the time each step has had so far, so a step's end carries its own time and not the whole job's
	// (the ends are written together when the run finishes).
	stepSince time.Time
	stepSpent map[string]time.Duration
	// stepped is true once the run entered a step. A run that ended before any step began (the
	// original's check kept it) ended none of them, so none gets an end saying it did work.
	stepped bool
}

// stepMark is one step's identity, as the step events carry it.
type stepMark struct {
	ID, Type, Name string
	Index          int
}

// enterStep makes the named step the one the run is in. An id the plan never decided clears the
// mark: the line belongs to the job, not a step.
func (e *engine) enterStep(id string) {
	e.closeStep()
	e.cur = e.stepMarkFor(id)
	if e.cur.Index > 0 {
		e.stepSince = e.env.now()
		e.stepped = true
	}
}

// closeStep adds the current step's open span to its time, so the step that is left stops counting.
func (e *engine) closeStep() {
	if e.cur.Index > 0 && !e.stepSince.IsZero() {
		if e.stepSpent == nil {
			e.stepSpent = map[string]time.Duration{}
		}
		e.stepSpent[e.cur.ID] += e.env.now().Sub(e.stepSince)
	}
	e.stepSince = time.Time{}
}

// stepTime is the time the step has had: its own work, not the run's.
func (e *engine) stepTime(id string) time.Duration {
	return e.stepSpent[id]
}

// stepMarkFor is the plan's step with this id, zero when the plan has none.
func (e *engine) stepMarkFor(id string) stepMark {
	for _, sd := range e.decisions.Steps {
		if sd.ID == id {
			return stepMark{ID: sd.ID, Type: sd.Type, Name: sd.Name, Index: sd.Index}
		}
	}
	return stepMark{}
}

func (e *engine) run(ctx context.Context) (res Result) {
	e.started = e.env.now()
	defer func() {
		// The original's size is the scan's, known before any step works: a run that failed before the
		// save still says how big the file was, for the card's "before" and the list's estimate.
		if res.SizeBefore == 0 {
			res.SizeBefore = e.in.Size
		}
		// The failed step's end carries the sentence too, but the job history and the Log tab show run ends and not step
		// ends, so the sentence is one visible line (the run's end).
		e.finishSteps(res)
		e.runEnd(res)
	}()
	e.runStart()

	// 0. A share library whose share has dropped: the job waits for the share, not a failure and
	// not a try (L-SCAN-7), and nothing is read from a mount that does not answer.
	if res = e.shareDropped(ctx); res.Outcome != "" {
		return res
	}

	// 1. Re-check the file against what the scan recorded.
	if res = e.recheck(ctx); res.Outcome != "" {
		return res
	}

	// 2. Probe the source.
	var info media.Info
	if info, res = e.probeSource(ctx); res.Outcome != "" {
		return res
	}

	// 3. Load the revision and let every step decide.
	rev, err := e.revision(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return cancelled()
		}
		return fatal("invalid_flow", err.Error(), "", NextOpenWorkflow)
	}
	var decisions Decisions
	var plan encode.Plan
	if decisions, plan, res = e.plan(ctx, rev, info); res.Outcome != "" {
		return res
	}
	if !decisions.Work() {
		labels := make([]string, 0, len(decisions.Steps))
		for _, s := range decisions.Steps {
			labels = append(labels, s.Decision.Label)
		}
		return skip("flow.nothing", strings.Join(labels, "; "))
	}
	e.decisions = decisions

	// 3a. Decode the original before anything is written (L-SAFE-4): a damaged file is kept with its
	// reason, never converted, and its damage is never blamed on the encoder. Light damage converts.
	if res = e.sourceCheck(ctx, info); res.Outcome != "" {
		return res
	}

	// 3b. Measure the loudness of every track whose loudness will be evened out (L-AUD-15). The
	// measurement only feeds Build's filter, so it happens after the steps have agreed there is
	// work and before the command is written. Its lines belong to the step that encodes the file.
	e.enterStep(e.encodeOwner(decisions))
	if res = e.measureLoudness(ctx, &plan, info); res.Outcome != "" {
		return res
	}

	// 4. Where the new file goes: its staging folder, and the name the place will use. The name is
	// resolved now, when subtitles become .srt files, because their names are built from it; Place
	// still never overwrites anything, so a file that appears meanwhile moves the new file instead.
	// Staging and placing are the Save step's work; the encode in step 5 is its own step's.
	e.enterStep("save")
	if res = ctxStop(ctx); res.Outcome != "" {
		return res
	}
	extracts, err := encode.Extracts(plan, info)
	if err != nil {
		return fatal("encode.plan_failed", err.Error(), e.encodeOwner(decisions), NextFixWorkflow)
	}
	if len(extracts) > 0 && !e.in.Try {
		// A replace takes the original's stem with the new extension. The swap moves the original out first, and
		// refuses a final name another file already holds (replace.failed, the original back), so the name is not
		// renamed here (review #865).
		if !e.replace {
			name, err := safety.FreeName(plan.Output)
			if err != nil {
				// Nothing has been written yet: the original is untouched and no new file exists.
				return fatal("save.name_failed",
					"The original was left as it is and no new file was made, because no free name for it could be found. ("+err.Error()+")",
					"save", NextFreeName)
			}
			plan.Output = name
		}
		// A subtitle file name taken already stops the run now, before anything is written: the
		// person moves or renames that file and retries (L-AUD-25).
		for _, x := range extracts {
			// A replace may write over a subtitle file of ours: it is trashed before it is placed (below). Any other
			// file of that name still refuses, as it always has.
			if p := encode.SrtName(plan.Output, x.Part); exists(p) && !(e.replace && e.ownSubtitle(p)) {
				return Result{Outcome: OutcomeFatal, Reason: "save.srt_exists", Message: srtTaken(p),
					FailedStep: "save", NextAction: NextMoveSrt}
			}
		}
	}
	// A run removes its staging folder on the way out, and a share that had gone made that removal
	// fail, so the folder is still on the share. The job's next pass removes it before it stages,
	// and removes only this job's: the folder is named for it, so another job staging beside it is
	// never touched. A try has no job and nothing to clear (S3-7 slice 5).
	if e.in.JobID != 0 {
		rep, err := safety.SweepJob(e.in.StageBase, plan.Output, e.in.JobID)
		for _, p := range rep.Removed {
			e.emit(events.Event{Kind: events.KindMove, Level: events.LevelInfo,
				Message: "Removed the staging folder an earlier attempt left: " + filepath.Base(p),
				Data:    map[string]any{"from": p}})
		}
		if err != nil {
			e.warn("The staging folder an earlier attempt left could not be removed: " + err.Error())
		}
	}
	// The output is staged beside its destination (a try stages in the app's temp folder instead).
	// The encoder writes the staged file, not the destination, so nothing appears there until Place
	// has checked the result; extracted subtitles are staged in the same private folder.
	staged, err := e.env.Safety.Stage(e.in.StageBase, plan.Output, e.in.JobID)
	if err != nil {
		return fatal("save.stage_failed", err.Error(), "save", NextDestination)
	}
	placed := false
	// A stage-only run hands its folder to the server, which removes it after the commit.
	kept := false
	defer func() {
		if !placed && !kept {
			os.RemoveAll(staged.Folder)
		}
	}()
	if len(extracts) > 0 {
		plan.SidecarDir = staged.Folder
	}
	if plan.RateControl != nil && plan.RateControl.TwoPass {
		// The passes share their statistics through files in the job's own staging folder; they are
		// removed when the encode ends, so a folder that is kept or handed on carries only the file.
		plan.PassLog = filepath.Join(staged.Folder, passLogName)
	}

	// 5. Convert. Inside one attempt the file goes down the ladder — the full pipeline, then the
	// hybrid, then the processor — and never back up (L-HW-5). The command, the encoder chosen, the
	// progress and every fallback belong to the step that encodes the file.
	e.enterStep(e.encodeOwner(decisions))
	converted := e.convert(ctx, plan, info, decisions, staged)
	if plan.PassLog != "" {
		if err := removePassLog(plan.PassLog); err != nil {
			e.warn("The two-pass statistics could not be removed: " + err.Error())
		}
	}
	// The encode is complete when convert returns no outcome: the file was written by its last rung.
	e.encoded = converted.Outcome == ""
	// The staging folder sits beside its destination, so for a share library it is on the share. A
	// share that goes while the file is being encoded breaks every path step after this one (the
	// probe, the size stat), which would fail the file for the share's fault. Asked again here, it is
	// a drop: the job waits, the original was never touched, and the share coming back converts it.
	if res = e.shareDropped(ctx); res.Outcome != "" {
		return res
	}
	if converted.Outcome != "" {
		return converted
	}

	// 6. Check the result against the source (§7.1 checks 1-3 in stage 1). Checking, measuring and
	// placing the new file are the Save step's work.
	e.enterStep("save")
	want, err := e.verifyWant(plan, info)
	if err != nil {
		return fatal("encode.plan_failed", err.Error(), "save", NextFixWorkflow)
	}
	verdict, err := e.env.Safety.Verify(ctx, e.env.Media, e.env.SafetyLog, staged, info, want, safety.DefaultVerifyTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return cancelled()
		}
		// A check that could not run is not a no: the file may be fine (L-SAFE-1).
		return Result{
			Outcome: OutcomeMayPass, Reason: "check.unavailable",
			Message:    fmt.Sprintf("The new file could not be checked: %v", err),
			SizeBefore: e.in.Size, NextAction: NextTriedAgain,
		}
	}
	if !verdict.OK {
		return Result{
			Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: verdict.Code,
			Message: verdict.Message, NextAction: verdict.NextAction,
		}
	}

	// Each subtitle that was to be saved as a file was written, and is not empty.
	for k := range extracts {
		st, err := os.Lstat(encode.StagedSidecar(plan.SidecarDir, k))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return Result{Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: "subtitle.not_saved",
				Message: "A subtitle could not be saved as a separate file, so the original was kept."}
		}
	}

	// A stage-only run stops here: its result has been checked, and the file it made is still in
	// its staging folder. The server commits it with its own safety, so this run places nothing and
	// leaves the folder for it (L-REM-3).
	if e.in.StageOnly {
		report, res := e.stagedReport(staged, plan, extracts)
		if res.Outcome != "" {
			return res
		}
		kept = true
		return Result{
			Outcome: OutcomeSmaller, SizeBefore: e.in.Size, SizeAfter: report.SizeAfter, Staged: report,
			Message: "The new file passed the checks; the server puts it in place.",
		}
	}

	// 7. The size rule: a result that is not smaller is not worth keeping.
	st, err := os.Stat(staged.Path)
	if err != nil {
		return fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	after := st.Size()
	e.size(e.in.Size, after)
	// A try stops here: its result has been checked and measured. Nothing is placed, and the
	// staging is removed by the deferred cleanup (placed stays false).
	if e.in.Try {
		return Result{Outcome: OutcomeSmaller, SizeBefore: e.in.Size, SizeAfter: after}
	}
	if e.notSmaller(after) {
		return Result{
			Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, SizeAfter: after,
			Reason: "size.not_smaller", Message: "The new file is not smaller, so the original was kept.",
		}
	}

	// 8. Put it in place, never overwriting anything (L-SAFE-10).
	return e.putInPlace(ctx, plan, extracts, staged, after, &placed)
}

// putInPlace is a run's step 8: the checked, measured file goes in place without overwriting anything. The .srt
// files go beside it first, each recorded before it is placed, so a name taken mid-run leaves nothing behind and a
// crash never leaves one of ours unaccounted for (L-AUD-25). placed says the new file is in place, which keeps the
// staging folder on the way out. A paired machine's server commits a stage-only run through this method too, so the
// one place that may replace an original is this safety code (L-REM-3).
func (e *engine) putInPlace(ctx context.Context, plan encode.Plan, extracts []encode.StreamPlan, staged safety.Staged, after int64, placed *bool) Result {
	if res := ctxStop(ctx); res.Outcome != "" {
		return res
	}
	// The share is asked again before the first destructive move: a share that went while the file
	// was being encoded leaves the original where it is and the job waiting (risk 1). Only the
	// staging in the data folder is removed, by the cleanup above.
	if res := e.shareDropped(ctx); res.Outcome != "" {
		return res
	}
	if e.replace {
		if res := e.trashOwnSubtitles(plan, extracts); res.Outcome != "" {
			return res
		}
		// A stop after the earlier subtitles moved to the trash and before anything is placed puts them back (review #869).
		if ctx.Err() != nil {
			e.restoreTrashed()
			return cancelled()
		}
	}
	// Whoever could read the original must be able to read the new file too.
	e.likeTheOriginal(staged.Path)
	sidecars, res := e.placeSidecars(plan, extracts, staged)
	if res.Outcome != "" {
		if !e.restoreTrashed() && res.Reason == "save.srt_exists" {
			// The earlier subtitle could not go back, so "nothing was changed" is not true: say where it is (review #869).
			res.Message = strings.Replace(res.Message, "Nothing was changed. ", "", 1) +
				" The earlier subtitle could not go back, so it is in the library's trash folder."
		}
		return res
	}
	if e.replace {
		return e.replaceOriginal(ctx, staged, plan.Output, after, placed, sidecars)
	}
	final, err := e.env.Safety.Place(ctx, staged, plan.Output)
	if err != nil {
		if ctx.Err() != nil {
			// Whether the new file went in is not known: the .srt records stay, and the next start
			// removes the ones whose new file is not in place (RecoverSidecars).
			return cancelled()
		}
		if errors.Is(err, safety.ErrSourceLeftBehind) {
			// The new file is in place, so its subtitle files belong beside it and the job keeps
			// their names.
			e.move(staged.Path, final)
			*placed = true
			e.finishSidecars()
			outcome, _ := e.placedResult(after, "")
			return Result{
				Outcome: outcome, SizeBefore: e.in.Size, SizeAfter: after, OutputPath: final,
				Reason:  "source.not_removed",
				Message: "The new file is in place, but the original could not be removed.", FailedStep: "save",
			}
		}
		e.removeSidecars(sidecars) // the new file was not placed: our .srt files go again
		return fatal("save.failed", err.Error(), "save", NextDestination)
	}
	*placed = true
	e.move(staged.Path, final)
	e.finishSidecars()
	if final != plan.Output {
		e.warn("The new file was saved as " + filepath.Base(final) + ": a file with the name it was going to use appeared meanwhile, and the subtitle files kept the name for it.")
	}

	// 9. The result is in place; its probe is the last thing the log says.
	e.probeSide(ctx, "after", final)
	outcome, msg := e.placedResult(after, "Saved "+filepath.Base(final))
	return Result{
		Outcome: outcome, SizeBefore: e.in.Size, SizeAfter: after, OutputPath: final,
		Message: msg,
	}
}

// recheck compares the file to the scan's record. A file that moved on is looked at once more,
// so a copy that just finished is converted now and a file still being written goes back to the
// next scan.
func (e *engine) recheck(ctx context.Context) Result {
	if res := ctxStop(ctx); res.Outcome != "" {
		return res
	}
	src := e.in.Source
	lst, err := os.Lstat(src)
	if os.IsNotExist(err) {
		return skip("file.gone", "The file is gone.")
	}
	if err != nil {
		return fatal("file.unreadable", fmt.Sprintf("Cannot read %s: %v", src, err), "", NextFileReadable)
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return skip("file.linked", "The file is a link, and links are never converted.")
	}
	if !fsx.Inside(src, e.in.LibraryRoot) {
		return skip("file.outside_library", "The file is not inside its library.")
	}
	if ours(src) {
		return skip("file.ours", "The file is one this program made.")
	}
	if links, err := fsx.LinkCount(src); err == nil && links > 1 {
		return skip("file.shared", "The file has more than one name, so it is left alone.")
	}
	st, err := os.Stat(src)
	if err != nil {
		return fatal("file.unreadable", fmt.Sprintf("Cannot read %s: %v", src, err), "", NextFileReadable)
	}
	if e.in.FileID != "" {
		id, err := fsx.FileID(src)
		if err != nil {
			return fatal("file.unreadable", fmt.Sprintf("Cannot identify %s: %v", src, err), "", NextFileReadable)
		}
		// A network mount gets a new device number every time it is mounted, so the id's device
		// part is not compared: the same inode is the same file. The size and mtime below are the
		// rest of the record, and a replacement has another inode.
		if !fsx.SameFileID(id, e.in.FileID) {
			return skip("file.changed", "The file was replaced since it was scanned.")
		}
	}
	if st.Size() == e.in.Size && (e.in.MTime.IsZero() || st.ModTime().Equal(e.in.MTime)) {
		return Result{}
	}

	size, mtime := st.Size(), st.ModTime()
	e.env.sleep(recheckLook)
	st2, err := os.Stat(src)
	if os.IsNotExist(err) {
		return skip("file.gone", "The file is gone.")
	}
	if err != nil {
		return fatal("file.unreadable", fmt.Sprintf("Cannot read %s: %v", src, err), "", NextFileReadable)
	}
	if st2.Size() != size || !st2.ModTime().Equal(mtime) {
		return Result{Outcome: OutcomeRequeue, Reason: "file.still_changing",
			Message: "The file is still being written, so the next scan will look at it again."}
	}
	return skip("file.changed", "The file changed since it was scanned.")
}

// ours is the staging-folder rule: a hidden file, or a path inside a *.syp-tmp folder, is this
// program's own work and is never converted.
func ours(path string) bool {
	if strings.HasPrefix(filepath.Base(path), ".") {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.HasSuffix(strings.ToLower(part), ".syp-tmp") {
			return true
		}
	}
	return false
}

// probeSource reads the file and writes the "before" probe event.
func (e *engine) probeSource(ctx context.Context) (media.Info, Result) {
	info, err := e.env.Media.Probe(ctx, e.in.Source)
	if err != nil {
		if ctx.Err() != nil {
			return media.Info{}, cancelled()
		}
		if errors.Is(err, media.ErrNotMedia) {
			return media.Info{}, skip("source.unreadable", "The file could not be read as media.")
		}
		// ffprobe missing or crashing says nothing about this file (L-SAFE-5).
		return media.Info{}, Result{Outcome: OutcomeMayPass, Reason: "source.uncheckable",
			Message: fmt.Sprintf("The file could not be read: %v", err), NextAction: NextTriedAgain}
	}
	e.probeEvent("before", info)
	return info, Result{}
}

// revision loads the saved flow the job names. A try brings its own flow, which has no revision.
func (e *engine) revision(ctx context.Context) (Revision, error) {
	if e.in.Flow != nil {
		return Revision{Flow: *e.in.Flow}, nil
	}
	if e.env.LoadRevision == nil {
		return Revision{}, errors.New("no revision loader")
	}
	f, err := e.env.LoadRevision(ctx, e.in.WorkflowID, e.in.Revision)
	if err != nil {
		return Revision{}, err
	}
	return Revision{WorkflowID: e.in.WorkflowID, Rev: e.in.Revision, Flow: f}, nil
}

// plan frames every step with step_start, decision and step_end, exactly like a run's log should
// read even when a step's plan refuses.
func (e *engine) plan(ctx context.Context, rev Revision, info media.Info) (Decisions, encode.Plan, Result) {
	var d Decisions
	var plan encode.Plan
	if problems := shapeProblems(rev.Flow); len(problems) > 0 {
		return d, plan, fatal("invalid_flow", strings.Join(problems, " "), "", NextOpenWorkflow)
	}
	e.setSaveMode(rev.Flow)
	for i, ref := range rev.Flow.Steps {
		if res := ctxStop(ctx); res.Outcome != "" {
			return d, plan, res
		}
		name := ref.Type
		if st, ok := stepByType(ref.Type); ok {
			name = st.Def().Name
		}
		e.stepEvent(events.KindStepStart, ref, name, i+1, events.LevelInfo, "", stepSentence(i+1, name), 0, nil)

		step, settings, err := decodeStep(ref)
		if err != nil {
			e.stepEvent(events.KindStepEnd, ref, name, i+1, events.LevelError, "setting.invalid", err.Error(), 0, nil)
			return d, plan, fatal("invalid_settings", err.Error(), ref.ID, NextFixSettings)
		}
		decision, err := step.Plan(settings, PlanInput{Info: info, Env: e.env}, &plan)
		if err != nil {
			pe := planError(ref.ID, err)
			e.stepEvent(events.KindStepEnd, ref, name, i+1, events.LevelError, pe.Code, pe.Message, 0, nil)
			return d, plan, Result{Outcome: OutcomeFatal, Reason: pe.Code, Message: pe.Message,
				FailedStep: pe.Step, NextAction: orDefault(pe.NextAction, nextForPlan(pe.Code))}
		}
		sd := StepDecision{ID: ref.ID, Type: ref.Type, Name: name, Version: ref.Version, Index: i + 1, Decision: decision}
		d.Steps = append(d.Steps, sd)
		e.decisionEvent(sd)
		// The step's own note lines (the subtitle sentence on the Audio step) belong to its plan, so they are written now.
		for _, line := range decision.Lines {
			e.stepNote(ref, name, i+1, line)
		}
		// The end is written once the run's outcome is known (finishSteps): a step is not Done while the file is
		// still being encoded, and the step a failed run stopped at is the one that says so.
		e.planned = append(e.planned, pendingStep{ref: ref, name: name, index: i + 1, decision: decision})
	}
	return d, plan, Result{}
}

// encodeOwner is the step that owns the encoder: the video step, or the audio step when only the
// audio is doing work.
func (e *engine) encodeOwner(d Decisions) string {
	for _, s := range d.Steps {
		if s.ID == "video" && s.Decision.Work {
			return "video"
		}
	}
	for _, s := range d.Steps {
		if s.ID == "audio" && s.Decision.Work {
			return "audio"
		}
	}
	return "video"
}

// verifyWant is what the result must keep: the audio the plan writes (each with its language and
// channels, since a conversion changes the channels) and the subtitle languages it maps.
func (e *engine) verifyWant(plan encode.Plan, info media.Info) (safety.Want, error) {
	audio, _, err := encode.AudioOutputs(plan, info)
	if err != nil {
		return safety.Want{}, err
	}
	_, subtitles, err := encode.KeptStreams(plan, info)
	if err != nil {
		return safety.Want{}, err
	}
	subByIndex := make(map[int]media.SubtitleTrack, len(info.Subtitles))
	for _, s := range info.Subtitles {
		subByIndex[s.Index] = s
	}
	var want safety.Want
	for _, a := range audio {
		want.Audio = append(want.Audio, safety.WantedAudio{Language: a.Language, Channels: a.Channels})
	}
	for _, i := range subtitles {
		want.SubtitleLanguages = append(want.SubtitleLanguages, subByIndex[i].Language)
	}
	want.Video = wantedVideo(plan, info)
	want.Video.Encoder = e.videoEncoder
	return want, nil
}

// wantedVideo is the picture the plan writes (L-SAFE-3, K4): the upright size, and the colour
// description Build writes for it. A copied video has no new picture, so its zero value compares
// nothing.
func wantedVideo(plan encode.Plan, info media.Info) safety.WantedVideo {
	if plan.Video.Codec == encode.CodecCopy {
		return safety.WantedVideo{}
	}
	main := info.MainVideo()
	if main == nil {
		return safety.WantedVideo{}
	}
	w, h := encode.OutputSize(*main, plan.Video.Scale)
	want := safety.WantedVideo{Compare: true, Width: w, Height: h}
	switch {
	case plan.Video.HDR == encode.HDRTonemap:
		// A tone-mapped picture is described as BT.709. Build refuses tone-mapping for now, so this
		// is the expectation for when it lands.
		want.ColorPrimaries, want.ColorTransfer, want.ColorSpace = "bt709", "bt709", "bt709"
	case main.HDRKind() != "SDR":
		// Keeping HDR: Build writes the source's description, with HDR10's defaults where the
		// probe found none.
		want.ColorPrimaries = orDefault(main.ColorPrimaries, "bt2020")
		want.ColorTransfer = orDefault(main.ColorTransfer, "smpte2084")
		want.ColorSpace = orDefault(main.ColorSpace, "bt2020nc")
	default:
		// An SDR picture keeps the source's description. Empty means the probe found none, and
		// then that tag is not compared.
		want.ColorPrimaries, want.ColorTransfer, want.ColorSpace = main.ColorPrimaries, main.ColorTransfer, main.ColorSpace
	}
	return want
}

// orDefault is value, or fallback when value is empty.
func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// loudnessBudget is L-AUD-15's cap on the whole analysis: ten minutes across every track. Past it,
// every track is left un-normalized rather than half-normalized.
const loudnessBudget = 10 * time.Minute

// sourceCheck decodes the original before anything is written (L-SAFE-4). A damaged original is kept
// with its reason and never converted; light damage converts. A check that could not run is not a
// "no" (L-SAFE-1).
func (e *engine) sourceCheck(ctx context.Context, info media.Info) Result {
	verdict, err := e.env.Safety.CheckSource(ctx, e.env.Media, e.env.SafetyLog, info.Path, info, 0)
	if err != nil {
		if ctx.Err() != nil {
			return cancelled()
		}
		return Result{
			Outcome: OutcomeMayPass, Reason: "check.unavailable",
			Message:    fmt.Sprintf("The original file could not be checked: %v", err),
			SizeBefore: e.in.Size, NextAction: NextTriedAgain,
		}
	}
	if !verdict.OK {
		return Result{
			Outcome: OutcomeBiggerKept, SizeBefore: e.in.Size, Reason: verdict.Code,
			Message: verdict.Message, NextAction: verdict.NextAction,
		}
	}
	return Result{}
}

// measureLoudness fills in each converting track's loudness before Build writes the filter. A
// failed measurement leaves that track as it is; running past the budget drops them all.
func (e *engine) measureLoudness(ctx context.Context, plan *encode.Plan, info media.Info) Result {
	var targets []int
	for i, a := range plan.Audio {
		if a.Action != encode.StreamConvert || !a.Loudnorm {
			continue
		}
		// A track whose rate is unknown cannot be measured without guessing the rate to restore
		// afterwards (L-AUD-15).
		if t := sourceAudio(info.Audio, a.Index); t == nil || t.SampleRate <= 0 {
			continue
		}
		targets = append(targets, i)
	}
	if len(targets) == 0 {
		return Result{}
	}
	deadline := e.env.now().Add(loudnessBudget)
	for _, i := range targets {
		if res := ctxStop(ctx); res.Outcome != "" {
			return res
		}
		remaining := deadline.Sub(e.env.now())
		if remaining <= 0 {
			clearLoudness(plan)
			e.warn("Evening out loudness took too long, so no track's loudness is changed.")
			return Result{}
		}
		mctx, cancel := context.WithTimeout(ctx, remaining)
		run, err := e.env.Media.Run(mctx, encode.LoudnessArgs(e.in.Source, plan.Audio[i].Index), nil)
		timedOut := mctx.Err() != nil
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return cancelled()
			}
			if timedOut {
				clearLoudness(plan)
				e.warn("Evening out loudness took too long, so no track's loudness is changed.")
				return Result{}
			}
			e.warn("A track's loudness could not be measured, so it is kept as it is.")
			continue
		}
		l, perr := encode.ParseLoudness(run.KeyLines)
		if perr != nil {
			e.warn("A track's loudness could not be measured, so it is kept as it is.")
			continue
		}
		plan.Audio[i].Loudness = l
	}
	return Result{}
}

// clearLoudness forgets every measurement, so Build writes no loudnorm filter at all.
func clearLoudness(plan *encode.Plan) {
	for i := range plan.Audio {
		plan.Audio[i].Loudness = nil
	}
}

func sourceAudio(tracks []media.AudioTrack, index int) *media.AudioTrack {
	for i := range tracks {
		if tracks[i].Index == index {
			return &tracks[i]
		}
	}
	return nil
}

// writeRaw writes ffmpeg's tail to the raw file.
func (e *engine) writeRaw(r media.Result) {
	if e.env.Raw == nil || len(r.KeyLines) == 0 {
		return
	}
	for _, line := range r.KeyLines {
		fmt.Fprintln(e.env.Raw, line)
	}
}

// rawLine writes one line to the raw file as it happens, so a step that runs for minutes is not
// silent in the job's log until ffmpeg exits. A run without a raw file discards it.
func (e *engine) rawLine(line string) {
	if e.env.Raw == nil || line == "" {
		return
	}
	fmt.Fprintln(e.env.Raw, line)
}

// progressNoteEvery is the least time between stored progress notes. A note is stored only when the
// percent has moved since the last stored note, so a stuck encode stores nothing and a moving one
// writes at most one line per interval. The live progress frame is separate and keeps its cadence.
const progressNoteEvery = 30 * time.Second

// progress is the encode run's progress callback: the block goes to the worker as before, and at a
// sane rate its line also lands in the job's log — a note event the Job log page reads while the
// job runs, and the raw file. The returned finish func stores the run's last line, so the history
// ends at the real end even when it arrives inside the interval. total is the source's length, so
// the line can say how far along the encode is.
func (e *engine) progress(total time.Duration) (func(media.Progress), func()) {
	var nextLive, lastNote time.Time
	lastKey := ""
	haveKey := false
	var last media.Progress
	haveProgress := false
	store := func(p media.Progress) {
		lastKey, haveKey = progressKey(p, total), true
		line := progressLine(p, total)
		if e.passes > 1 {
			line = fmt.Sprintf("Pass %d of %d: %s", e.pass, e.passes, line)
		}
		e.emit(events.Event{Kind: events.KindNote, Level: events.LevelInfo, Message: line})
		e.rawLine(line)
	}
	cb := func(p media.Progress) {
		if e.env.Progress != nil {
			e.env.Progress(p)
		}
		now := e.env.now()
		// The job's live numbers go to its events once a second, and only when the source's length is known.
		if total > 0 && (nextLive.IsZero() || !now.Before(nextLive)) {
			nextLive = now.Add(liveProgressEvery)
			e.emit(events.Event{Kind: events.KindProgress, Level: events.LevelInfo,
				Progress: liveProgressOf(p, total, e.encoder, len(e.decisions.Steps), e.pass, e.passes)})
		}
		last, haveProgress = p, true
		// Size, fps and speed jitter every tick; only a moved percent (or clock) is worth a line.
		if haveKey && progressKey(p, total) == lastKey {
			return
		}
		if !lastNote.IsZero() && now.Before(lastNote.Add(progressNoteEvery)) {
			return
		}
		lastNote = now
		store(p)
	}
	finish := func() {
		if !haveProgress || (haveKey && progressKey(last, total) == lastKey) {
			return
		}
		store(last)
	}
	return cb, finish
}

// progressKey is progressLine's meaningful part: the percent when the source's length is known,
// otherwise the clock. Size, fps and speed jitter every tick and do not make a new note.
func progressKey(p media.Progress, total time.Duration) string {
	if total > 0 {
		return strconv.Itoa(progressPct(p.OutTime, total))
	}
	return clockOf(p.OutTime)
}

// progressPct is how far along the encode is, rounded and held to 0-100. total must be positive.
func progressPct(out, total time.Duration) int {
	pct := int(float64(out)/float64(total)*100 + 0.5)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

// progressLine is one progress line: how far along the encode is, the size so far, the frame rate
// and the speed. The percent needs the source's length; without one the line gives the time alone.
func progressLine(p media.Progress, total time.Duration) string {
	line := "Encoded " + clockOf(p.OutTime)
	if total > 0 {
		line = fmt.Sprintf("Encoded %d%% (%s)", progressPct(p.OutTime, total), clockOf(p.OutTime))
	}
	if p.TotalSize > 0 {
		line += ", " + humanBytes(p.TotalSize)
	}
	if p.FPS > 0 {
		line += fmt.Sprintf(", %.1f fps", p.FPS)
	}
	if p.Speed > 0 {
		line += ", " + trimFloat(p.Speed) + "x"
	}
	return line
}

// clockOf is a duration as h:mm:ss, the way a progress line reads.
func clockOf(d time.Duration) string {
	s := int64(d / time.Second)
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, (s%3600)/60, s%60)
}

// The events. Each one names the job and the file's library and worker, so a log line read on its
// own still says where it came from.

func (e *engine) emit(ev events.Event) {
	if e.env.Bus == nil {
		return
	}
	ev.JobID = e.in.JobID
	ev.Attempt = e.in.Attempt
	ev.LibraryID = e.in.LibraryID
	ev.WorkerID = e.in.WorkerID
	// A line written while the run is in a step belongs to that step. The step's own events and the
	// decisions already carry theirs, so only a line without one is stamped.
	if ev.StepIndex == 0 && e.cur.Index > 0 {
		ev.StepID, ev.StepType, ev.StepName, ev.StepIndex = e.cur.ID, e.cur.Type, e.cur.Name, e.cur.Index
	}
	ev.TS = e.env.now()
	e.env.Bus.Emit(ev)
}

func (e *engine) runStart() {
	e.emit(events.Event{
		Kind: events.KindRunStart, Level: events.LevelInfo,
		Message: "Starting " + filepath.Base(e.in.Source),
		Data: map[string]any{
			"workflowId": e.in.WorkflowID,
			"revision":   e.in.Revision,
			"source":     e.in.Source,
			"appVersion": e.env.AppVersion,
		},
	})
}

// failureKeyLines is how many of ffmpeg's tail lines the failed step's block carries.
const failureKeyLines = 20

// keyLineLevel reads a tool's own stderr line at the level it names: x265 writes "[info]" lines beside the
// encode (its version and build), and ffmpeg tags warnings. A line that names no level is a real error —
// it is there because the run failed.
func keyLineLevel(line string) events.Level {
	switch {
	case strings.Contains(line, "[info]"):
		return events.LevelInfo
	case strings.Contains(line, "[warning]"), strings.Contains(line, "[warn]"):
		return events.LevelWarn
	}
	return events.LevelError
}

func (e *engine) runEnd(res Result) {
	// The run's own end line is the job's, not the current step's: the step's lines were stamped as
	// they happened.
	e.cur = stepMark{}
	// A failure's ffmpeg tail is written under the step that failed, so the log says why there.
	// The failure sentence stays the run end's one visible line (#1005): it is not written again.
	mark := e.stepMarkFor(res.FailedStep)
	if mark.Index > 0 {
		failed := func(message string, level events.Level) events.Event {
			return events.Event{Kind: events.KindError, Level: level,
				StepID: mark.ID, StepType: mark.Type, StepName: mark.Name, StepIndex: mark.Index,
				Message: message}
		}
		for i, line := range res.KeyLines {
			if i == failureKeyLines {
				break
			}
			e.emit(failed(line, keyLineLevel(line)))
		}
	}
	level := events.LevelInfo
	switch res.Outcome {
	case OutcomeFatal:
		level = events.LevelError
	case OutcomeMayPass, OutcomeCancelled, OutcomeRequeue:
		level = events.LevelWarn
	}
	// The run's end says the failure in the tool's own words when there are some (the card shows the
	// sentence); otherwise it says the message. A check that kept the original says why in the job's
	// decision line ("Original kept · <reason>"), so its run end says nothing.
	message := res.Message
	if res.RawMessage != "" {
		message = res.RawMessage
	}
	if res.Outcome == OutcomeBiggerKept && res.SizeAfter == 0 {
		message = ""
	}
	end := events.Event{
		Kind: events.KindRunEnd, Level: level,
		Message: message, Reason: res.Reason, NextAction: res.NextAction,
		SizeBefore: res.SizeBefore, SizeAfter: res.SizeAfter,
		DurationMS: e.env.now().Sub(e.started).Milliseconds(),
		Data: map[string]any{
			"outcome":    string(res.Outcome),
			"outputPath": res.OutputPath,
			"failedStep": res.FailedStep,
		},
	}
	// A failed run's end line is shown under the step that failed, beside its key lines, not under
	// the last step that happened to start.
	if mark.Index > 0 {
		end.StepID, end.StepType, end.StepName, end.StepIndex = mark.ID, mark.Type, mark.Name, mark.Index
	}
	e.emit(end)
}

func (e *engine) probeEvent(side string, info media.Info) {
	e.emit(events.Event{Kind: events.KindProbe, Level: events.LevelInfo, Message: probeSentence(info),
		Data: map[string]any{"side": side, "tracks": media.Summarize(info)}})
}

// probeSide is the probe after a placement. Its failure is not a run failure: the file is in
// place either way, so the event is only written when the probe answers.
func (e *engine) probeSide(ctx context.Context, side, path string) {
	info, err := e.env.Media.Probe(ctx, path)
	if err != nil {
		return
	}
	e.probeEvent(side, info)
}

func (e *engine) stepEvent(kind events.Kind, ref StepRef, name string, index int, level events.Level,
	code, message string, dur time.Duration, data map[string]any) {
	e.emit(events.Event{
		Kind: kind, Level: level, Code: code, Message: message,
		StepID: ref.ID, StepType: ref.Type, StepName: name, StepIndex: index,
		DurationMS: dur.Milliseconds(), Data: data,
	})
	// The raw file gets the same step lines as they happen, so it reads as the run did.
	e.rawLine(message)
}

func (e *engine) decisionEvent(sd StepDecision) {
	port, label := "nothing", sd.Decision.Label
	if sd.Decision.Work {
		port = "work"
	}
	e.emit(events.Event{
		Kind: events.KindDecision, Level: events.LevelInfo,
		StepID: sd.ID, StepType: sd.Type, StepName: sd.Name, StepIndex: sd.Index,
		Port: port, PortLabel: label, Reason: sd.Decision.Reason, Message: label,
		Data: sd.Decision.Detail,
	})
	// A note explains why the plan is not exactly what the settings asked for (a language that
	// matched nothing, a track kept so the file keeps its sound). It is a warning, not a refusal.
	for _, note := range sd.Decision.Notes {
		e.warn(note)
	}
}

// stepNote writes a plain line under a step: part of what the step did that its one-line decision
// cannot say. It carries the step, so the log places it in that step's section.
func (e *engine) stepNote(ref StepRef, name string, index int, message string) {
	e.emit(events.Event{
		Kind: events.KindNote, Level: events.LevelInfo, Message: message,
		StepID: ref.ID, StepType: ref.Type, StepName: name, StepIndex: index,
	})
	e.rawLine(message)
}

// warn writes a warning line for the job log.
func (e *engine) warn(message string) {
	e.emit(events.Event{Kind: events.KindWarning, Level: events.LevelWarn, Message: message})
}

func (e *engine) command(argv []string) {
	line := commandLine(argv)
	e.emit(events.Event{Kind: events.KindCommand, Level: events.LevelInfo, Message: line,
		Command: &events.Command{Argv: argv, Line: line}})
}

func (e *engine) size(before, after int64) {
	e.emit(events.Event{Kind: events.KindSize, Level: events.LevelInfo, Message: sizeSentence(before, after),
		SizeBefore: before, SizeAfter: after})
}

func (e *engine) move(from, to string) {
	e.emit(events.Event{Kind: events.KindMove, Level: events.LevelInfo,
		Message: filepath.Base(to), Data: map[string]any{"from": from, "to": to}})
}

// placeSidecars records the extracted subtitles and puts them beside the new file, never over
// another file (L-AUD-25). A record goes for every file not placed; one placed before a failure
// comes back while it is still exactly ours.
func (e *engine) placeSidecars(plan encode.Plan, extracts []encode.StreamPlan, staged safety.Staged) ([]safety.Sidecar, Result) {
	if len(extracts) == 0 {
		return nil, Result{}
	}
	vst, err := os.Stat(staged.Path)
	if err != nil {
		return nil, fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	vhash, err := fsx.SampleHash(staged.Path)
	if err != nil {
		return nil, fatal("save.read_failed", err.Error(), "save", NextDestination)
	}
	recs := make([]safety.Sidecar, 0, len(extracts))
	for k, x := range extracts {
		stagedSrt := encode.StagedSidecar(plan.SidecarDir, k)
		e.likeTheOriginal(stagedSrt)
		st, err := os.Stat(stagedSrt)
		if err != nil {
			return nil, fatal("subtitle.not_saved", err.Error(), "save", NextRetry)
		}
		h, err := fsx.SHA256(stagedSrt)
		if err != nil {
			return nil, fatal("subtitle.not_saved", err.Error(), "save", NextRetry)
		}
		recs = append(recs, safety.Sidecar{
			JobID: e.in.JobID, Path: encode.SrtName(plan.Output, x.Part),
			Bytes: st.Size(), MTime: st.ModTime().UnixNano(), Hash: h,
			VideoPath: plan.Output, VideoBytes: vst.Size(), VideoHash: vhash,
		})
	}
	if e.env.Sidecars != nil && e.in.JobID != 0 {
		if err := e.env.Sidecars.AddSidecars(recs); err != nil {
			// The records go in before any .srt is renamed into place and before Place: on this
			// path nothing has changed.
			return nil, fatal("subtitle.record_failed",
				"The subtitle files could not be recorded, so nothing was changed. ("+err.Error()+")",
				"save", NextRetry)
		}
	}
	var placed []safety.Sidecar
	for k, c := range recs {
		from := encode.StagedSidecar(plan.SidecarDir, k)
		err := renameSidecar(from, c.Path)
		if errors.Is(err, fsx.ErrNotRemoved) {
			// Linked into place, the staged name not removed: the file is placed and ours; the
			// staging folder's cleanup removes the leftover name.
			err = nil
		}
		if err != nil {
			e.dropSidecars(recs[k:])
			e.removeSidecars(placed)
			if errors.Is(err, os.ErrExist) {
				return nil, Result{Outcome: OutcomeFatal, Reason: "save.srt_exists", Message: srtTaken(c.Path),
					FailedStep: "save", NextAction: NextMoveSrt}
			}
			return nil, Result{Outcome: OutcomeFatal, Reason: "subtitle.place_failed",
				Message:    "A subtitle file could not be put next to the new file, so nothing was changed.",
				FailedStep: "save", NextAction: NextRetry}
		}
		e.move(from, c.Path)
		placed = append(placed, c)
	}
	return placed, Result{}
}

// likeTheOriginal gives a staged file the original's permission bits and group, and its owner when syp runs as root
// (a staged file is private, syp's own): in place it must be readable by whoever could read the original, such as a
// media server reading through the group. A change the system refuses keeps the file as it is, which is no reason to
// fail a good result; a group that could not be given is said once in the job log, with the fix. A chmod or chown
// changes neither the bytes nor the modification time that is recorded.
func (e *engine) likeTheOriginal(path string) {
	st, err := os.Stat(e.in.Source)
	if err != nil {
		return
	}
	if uid, gid, ok := fsx.Owner(e.in.Source); ok {
		if nowUID, nowGID, ok := fsx.Owner(path); ok {
			owner := -1
			if os.Geteuid() == 0 && nowUID != uid {
				owner = uid
			}
			if owner != -1 || nowGID != gid {
				if err := chown(path, owner, gid); err != nil && nowGID != gid && !e.groupWarned {
					e.groupWarned = true
					e.warn(groupNotGiven(gid))
				}
			}
		}
	}
	_ = os.Chmod(path, st.Mode().Perm())
}

// groupNotGiven is the job log's line for a new file that kept syp's group: what it means and what to change.
func groupNotGiven(gid int) string {
	name := strconv.Itoa(gid)
	if g, err := user.LookupGroupId(name); err == nil {
		name = g.Name
	}
	return "The new file could not be given the original's group (" + name + "), so something that reads the " +
		"original through that group may not read the new file. Add the syp user to the " + name + " group."
}

// dropSidecars forgets the records of files that were never placed.
func (e *engine) dropSidecars(list []safety.Sidecar) {
	if e.env.Sidecars == nil {
		return
	}
	for _, c := range list {
		if err := e.env.Sidecars.DropSidecar(c.JobID, c.Path); err != nil {
			e.warn("A subtitle file's record could not be dropped: " + err.Error())
		}
	}
}

// removeSidecars removes the .srt files this run placed, each only while it is still exactly ours;
// the record of one that is gone or not ours goes too. One that cannot be removed keeps its
// record, so the next start tries again.
func (e *engine) removeSidecars(list []safety.Sidecar) {
	for _, c := range list {
		removed, err := safety.RemoveSidecarIfOurs(c)
		if err != nil {
			e.warn("Could not remove the subtitle file " + c.Path + " put there before the new file was placed: " + err.Error() +
				". It is kept on record and removed at the next start.")
			continue
		}
		if removed {
			e.emit(events.Event{Kind: events.KindMove, Level: events.LevelInfo,
				Message: "Removed " + filepath.Base(c.Path), Data: map[string]any{"from": c.Path}})
		}
		if e.env.Sidecars != nil {
			if err := e.env.Sidecars.DropSidecar(c.JobID, c.Path); err != nil {
				e.warn("A subtitle file's record could not be dropped: " + err.Error())
			}
		}
	}
}

// finishSidecars is the place done: the job keeps the names of its .srt files and their records go.
func (e *engine) finishSidecars() {
	if e.env.Sidecars == nil || e.in.JobID == 0 {
		return
	}
	if err := e.env.Sidecars.FinishSidecars(e.in.JobID); err != nil {
		e.warn("The subtitle files were saved, but the job could not keep their names: " + err.Error())
	}
}

// exists says whether anything has this name.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// srtTaken is the sentence for a subtitle file name already there.
func srtTaken(name string) string {
	return fmt.Sprintf("A subtitle file named %s is already there. Nothing was changed. Move or rename that file, then press Retry.", filepath.Base(name))
}

// commandLine is the argv as one line a person can paste into a shell: an argument with nothing
// special in it stays bare, anything else is single-quoted.
func commandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = quoteArg(arg)
	}
	return strings.Join(parts, " ")
}

func quoteArg(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$&|;<>()*?[]{}!#~`") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func cancelled() Result {
	return Result{Outcome: OutcomeCancelled, Reason: "cancelled", Message: "The job was stopped."}
}

func skip(code, message string) Result {
	return Result{Outcome: OutcomeSkip, Reason: code, Message: message}
}

func fatal(code, message, step, next string) Result {
	return Result{Outcome: OutcomeFatal, Reason: code, Message: message, FailedStep: step, NextAction: next}
}

// ctxStop answers a cancelled context with the cancelled result, and continues otherwise.
func ctxStop(ctx context.Context) Result {
	if ctx.Err() != nil {
		return cancelled()
	}
	return Result{}
}

// ownSubtitle reports whether a file at path is a subtitle file this app recorded (ours). A store that cannot say
// refuses the check, so the file is not treated as ours.
func (e *engine) ownSubtitle(path string) bool {
	if e.env.Sidecars == nil {
		return false
	}
	recs, err := e.env.Sidecars.Sidecars()
	if err != nil {
		return false
	}
	for _, c := range recs {
		if c.Path == path {
			return true
		}
	}
	return false
}

// trashOwnSubtitles moves an earlier subtitle file of ours that a replace would write over into the library's trash
// and forgets its record, so the new file's subtitles can take the name. Nothing is deleted (review of S2-10b).
func (e *engine) trashOwnSubtitles(plan encode.Plan, extracts []encode.StreamPlan) Result {
	if e.env.Sidecars == nil {
		return Result{}
	}
	recs, err := e.env.Sidecars.Sidecars()
	if err != nil {
		return fatal("subtitle.record_failed", "The subtitle records could not be read, so nothing was changed. ("+err.Error()+")", "save", NextRetry)
	}
	for _, x := range extracts {
		p := encode.SrtName(plan.Output, x.Part)
		if !exists(p) {
			continue
		}
		for _, c := range recs {
			if c.Path != p {
				continue
			}
			trash, err := safety.TrashSidecar(filepath.Dir(p), c.JobID, p)
			if err != nil {
				e.restoreTrashed()
				return fatal("replace.subtitle_trash_failed",
					"An earlier subtitle file of this app could not be moved to the trash, so nothing was changed. ("+err.Error()+")",
					"save", NextRetry)
			}
			_ = e.env.Sidecars.DropSidecar(c.JobID, p)
			e.trashed = append(e.trashed, trashedSub{trash: trash, path: p, rec: c})
		}
	}
	return Result{}
}

// trashedSub is an earlier subtitle of ours moved to the trash for a replace, with the record it had.
type trashedSub struct {
	trash, path string
	rec         safety.Sidecar
}

// restoreTrashed puts back the earlier subtitles a refused replace moved to the trash: each goes to its name again
// (no-replace) and its record comes back. A name taken meanwhile leaves the file in the trash and says so.
func (e *engine) restoreTrashed() (allBack bool) {
	allBack = true
	for _, t := range e.trashed {
		if err := safety.RestoreSubtitle(t.trash, t.path); err != nil {
			allBack = false
			e.warn("The earlier subtitle " + filepath.Base(t.path) + " stays in the trash folder: " + err.Error() + ".")
			continue
		}
		if e.env.Sidecars != nil {
			_ = e.env.Sidecars.AddSidecars([]safety.Sidecar{t.rec})
		}
	}
	e.trashed = nil
	return allBack
}

// pendingStep is a step the plan decided, with what its end will say.
type pendingStep struct {
	ref      StepRef
	name     string
	index    int
	decision Decision
}

// finishSteps writes each planned step's end from the run's outcome. A success (or a run that may pass, or skip) ends every
// step done — unless the run ended before any step began, as a check that keeps the original does: those steps get no end,
// which the page reads as skipped. A fatal run ends the step it failed at (FailedStep) failed with the error sentence, ends
// the steps before it done, and leaves the steps after it unended: they did not run. A run that was cancelled or requeued
// ends no step done, since it did not finish: when the encode finished, its steps before the save are done; the save step
// stays unended.
func (e *engine) finishSteps(res Result) {
	e.closeStep()
	switch res.Outcome {
	case OutcomeCancelled, OutcomeRequeue:
		// A finished encode means the video and audio steps are done; a run stopped during the encode ends none. The save
		// step did not run either way, so it stays unended.
		if !e.encoded {
			return
		}
		for _, p := range e.planned {
			if p.ref.Type != "file.save" {
				e.endStepDone(p)
			}
		}
		return
	case OutcomeFatal:
		failed := -1
		for i, p := range e.planned {
			if p.ref.ID == res.FailedStep {
				failed = i
				break
			}
		}
		if failed < 0 {
			break // the run failed outside the planned steps: they all ran, and the run's end says why
		}
		for i, p := range e.planned {
			switch {
			case i < failed:
				e.endStepDone(p)
			case i == failed:
				// The end says the step failed; the reason is the run's end line alone, not a second copy here.
				e.stepEvent(events.KindStepEnd, p.ref, p.name, p.index, events.LevelError, res.Reason, p.decision.Label, e.stepTime(p.ref.ID), p.decision.Detail)
				return
			default:
				return
			}
		}
		return
	}
	if !e.stepped {
		return
	}
	for _, p := range e.planned {
		e.endStepDone(p)
	}
}

func (e *engine) endStepDone(p pendingStep) {
	e.stepEvent(events.KindStepEnd, p.ref, p.name, p.index, events.LevelInfo,
		p.decision.Reason, p.decision.Label, e.stepTime(p.ref.ID), p.decision.Detail)
}

// liveProgressEvery is how often a running encode's numbers are sent as progress events.
const liveProgressEvery = time.Second

// liveProgressOf is one progress block as the job's live numbers: the percent of the source's length, the speed,
// the time left at that speed, the frame rate and the encoder. A speed that is not known leaves the time left at zero.
//
// In a two-pass encode (pass of passes, passes > 1) each pass reads the whole source again: the percent is the share
// of every pass together, so pass 2 starts at 50 % rather than at 0, and the time left counts the passes still to
// come at this pass's speed.
func liveProgressOf(p media.Progress, total time.Duration, encoder string, steps, pass, passes int) *events.Progress {
	pct := float64(p.OutTime) / float64(total) * 100
	pct = math.Max(0, math.Min(100, pct))
	remaining := total - p.OutTime
	if remaining < 0 {
		remaining = 0
	}
	if passes > 1 && pass >= 1 && pass <= passes {
		pct = (float64(pass-1)*100 + pct) / float64(passes)
		remaining += time.Duration(passes-pass) * total
	} else {
		pass, passes = 0, 0
	}
	lp := &events.Progress{Pct: pct, Speed: p.Speed, FPS: p.FPS, Encoder: encoder, Steps: steps, Pass: pass, Passes: passes}
	if remaining > 0 && p.Speed > 0 {
		lp.ETAms = int64(float64(remaining) / p.Speed / float64(time.Millisecond))
	}
	return lp
}

// encoderLabel is the video encoder an argv names, in the encoders API's words: the value after -c:v (or -c:v:N),
// named for the card's vendor. "" when there is none or the stream is copied.
func encoderLabel(argv []string, vendor string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-c:v" || strings.HasPrefix(argv[i], "-c:v:") {
			return encode.EncoderWords(argv[i+1], vendor)
		}
	}
	return ""
}

// passLogName is the two-pass statistics' name in the staging folder; each encoder adds its own endings to it.
const passLogName = "twopass"

// removePassLog removes every file a two-pass encode wrote beside prefix: the encoders name their statistics by
// adding to it (x264's "-0.log" and "-0.log.mbtree", x265's ".stats" and ".stats.cutree"). The folder is the job's
// own, so nothing else in it starts with the name.
func removePassLog(prefix string) error {
	dir, base := filepath.Split(prefix)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var first error
	for _, ent := range entries {
		if !strings.HasPrefix(ent.Name(), base) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, ent.Name())); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}
