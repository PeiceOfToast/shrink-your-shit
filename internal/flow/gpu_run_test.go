// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// The ladder in a real run (L-HW-5, L-HW-7, L-HW-9): a card rung that fails on the encoder's
// account hands the staged file to the next rung; the other failures end the run where they are;
// ifGpuFails: stop never reaches the processor; and every rung's output is checked the same way.

const qsvLine = "Encoding on Intel Quick Sync (hevc_qsv); the card decodes the picture too."

// fullRung is the card decoding too; hybridRung is the card encoding frames the processor decoded.
func fullRung() encode.Rung {
	return encode.Rung{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Decode: encode.DecodeHardware}
}

func hybridRung() encode.Rung {
	return encode.Rung{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Decode: encode.DecodeSoftware}
}

// pickRungs is a picker that answers with these card rungs.
func pickRungs(rungs ...encode.Rung) func(flow.Want) (flow.Attempt, error) {
	return func(flow.Want) (flow.Attempt, error) {
		return flow.Attempt{Rungs: rungs, Line: qsvLine}, nil
	}
}

// pickReason is a picker that offers no card and says why.
func pickReason(reason string) func(flow.Want) (flow.Attempt, error) {
	return func(flow.Want) (flow.Attempt, error) { return flow.Attempt{Reason: reason}, nil }
}

// qsvPicker is the real worker's picker over a detected card that passed its tests: whether a job is
// offered the card is hw.Pick's decision, not the test's.
func qsvPicker() func(flow.Want) (flow.Attempt, error) {
	ans := hw.Answer{Devices: []hw.DeviceRecord{{
		Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"},
		Decode:    true, Scale: true,
	}}}
	return func(w flow.Want) (flow.Attempt, error) { return flow.PickFromAnswer(ans, w, nil), nil }
}

// failRun is an encode that ended with these key lines. `has no usable` etc. are left to the
// classifier; the error's own text is what the fatal message shows.
func failRun(lines ...string) fake.RunScript {
	return fake.RunScript{
		Result: media.Result{ExitCode: 1, KeyLines: lines},
		Err:    fmt.Errorf("run ffmpeg: ffmpeg exited with code 1: %s", strings.Join(lines, "\n")),
	}
}

// ladderRun runs the starter flow on one 1080p H.264 file with a picker and scripted encodes.
func ladderRun(t *testing.T, videoSettings string, pick func(flow.Want) (flow.Attempt, error), runs []fake.RunScript) (flow.Result, *fake.Media, *fakeSafety, *recorder) {
	t.Helper()
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}, Runs: runs}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	rev := starterFlow(t)
	if videoSettings != "" {
		rev.Steps[0].Settings = json.RawMessage(videoSettings)
	}
	env := newEnv(m, sf, bus, rev, &bytes.Buffer{})
	if pick != nil {
		env.Pick = pick
	}
	return flow.Run(context.Background(), runInput(t, root, src), env), m, sf, bus
}

// said is every log message the run wrote, of the kinds the ladder speaks in.
func said(bus *recorder, kinds ...events.Kind) []string {
	var out []string
	for _, e := range bus.all() {
		for _, k := range kinds {
			if e.Kind == k {
				out = append(out, e.Message)
			}
		}
	}
	return out
}

// TestTheLadderStepsDownFullThenHybridThenProcessor is L-HW-5's whole descent: both card rungs
// fail for the encoder, the processor converts the file, and the log says what happened at each
// step with L-HW-7's words.
func TestTheLadderStepsDownFullThenHybridThenProcessor(t *testing.T) {
	res, m, sf, bus := ladderRun(t, "", pickRungs(fullRung(), hybridRung()), []fake.RunScript{
		failRun("[hevc_qsv @ 0x55] Error creating a MFX session: -9."),
		failRun("[hevc_qsv @ 0x55] Error creating a MFX session: -9."),
		{},
	})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	argvs := m.Argvs()
	if len(argvs) != 3 {
		t.Fatalf("ran %d encodes, want full, hybrid and processor", len(argvs))
	}
	full, hybrid, processor := strings.Join(argvs[0], " "), strings.Join(argvs[1], " "), strings.Join(argvs[2], " ")
	if !strings.Contains(full, "-hwaccel qsv") || !strings.Contains(full, "hevc_qsv") {
		t.Errorf("first rung = %v, want the card decoding and encoding", argvs[0])
	}
	if strings.Contains(hybrid, "-hwaccel") || !strings.Contains(hybrid, "hevc_qsv") {
		t.Errorf("second rung = %v, want the hybrid (processor decodes, card encodes)", argvs[1])
	}
	if !strings.Contains(processor, "libx265") {
		t.Errorf("third rung = %v, want the processor", argvs[2])
	}
	want := []string{
		qsvLine,
		"The full graphics pipeline failed ([hevc_qsv @ 0x55] Error creating a MFX session: -9); the processor decodes for hevc_qsv.",
		"Intel Quick Sync (hevc_qsv) failed: [hevc_qsv @ 0x55] Error creating a MFX session: -9. Converted on the processor instead.",
	}
	if got := said(bus, events.KindNote, events.KindWarning); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the ladder's log lines =\n%q\nwant\n%q", got, want)
	}
	// #861: the result check runs on the processor's output with the plan's picture, exactly as it
	// would after a run that never touched a card.
	if !sf.gotWant.Video.Compare || sf.gotWant.Video.Width != 1920 || sf.gotWant.Video.Height != 1080 {
		t.Errorf("verify want = %+v, want the plan's 1920×1080 picture", sf.gotWant.Video)
	}
}

// TestTheLadderNeverGoesBackUp: once a rung failed, only the rungs below it run. The full pipeline
// failing does not make the ladder try it again after the processor.
func TestTheLadderNeverGoesBackUp(t *testing.T) {
	res, m, _, _ := ladderRun(t, "", pickRungs(fullRung(), hybridRung()), []fake.RunScript{
		failRun("Unknown encoder 'hevc_qsv'"),
		failRun("Unknown encoder 'hevc_qsv'"),
		failRun("some new failure"),
	})
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.failed" {
		t.Fatalf("result = %+v, want the processor's own failure", res)
	}
	argvs := m.Argvs()
	if len(argvs) != 3 {
		t.Fatalf("ran %d encodes, want exactly three: full, hybrid, processor", len(argvs))
	}
	if !strings.Contains(strings.Join(argvs[2], " "), "libx265") {
		t.Errorf("third rung = %v, want the processor", argvs[2])
	}
}

// TestTheLadderTruncatesTheStagedFileBetweenRungs: the next rung writes into the same file,
// emptied, not into a new one (L-HW-5).
func TestTheLadderTruncatesTheStagedFileBetweenRungs(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &writingMedia{
		Media: fake.Media{Probes: map[string]media.Info{src: info, want: info}, Runs: []fake.RunScript{
			failRun("Unknown encoder 'hevc_qsv'"),
			{},
		}},
		write: 300,
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	env := newEnv(m, sf, &recorder{}, starterFlow(t), &bytes.Buffer{})
	env.Pick = pickRungs(hybridRung())
	res := flow.Run(context.Background(), runInput(t, root, src), env)

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if len(m.sizes) != 2 {
		t.Fatalf("saw %d rung starts, want two", len(m.sizes))
	}
	if m.sizes[0] == 0 {
		t.Errorf("the first rung saw an empty file; want the staged file Stage made")
	}
	if m.sizes[1] != 0 {
		t.Errorf("the second rung saw %d bytes, want the partial file truncated", m.sizes[1])
	}
}

// TestTheLadderNeverStepsDownForTheProcessorsOwnFailures is L-HW-5's never list, on the hybrid
// rung: these failures end the run where they are, with no processor attempt after them.
func TestTheLadderNeverStepsDownForTheProcessorsOwnFailures(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
	}{
		{"a full disk", []string{"av_interleaved_write_frame(): No space left on device"}},
		{"refused settings", []string{"[out#0/mp4] Could not write header (incorrect codec parameters ?): Invalid argument",
			"Stream #0:1: not supported for mp4"}},
		{"an unwritable output", []string{"[out#0/mkv] Error opening output out.mkv: Permission denied"}},
		{"a missing source", []string{"[in#0 @ 0x55] Error opening input: No such file or directory"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, m, _, _ := ladderRun(t, "", pickRungs(hybridRung()), []fake.RunScript{
				failRun(c.lines...),
				{},
			})
			if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.failed" {
				t.Fatalf("result = %+v, want the card rung's own failure", res)
			}
			if n := len(m.Argvs()); n != 1 {
				t.Errorf("ran %d encodes, want one: the processor would hit this too", n)
			}
		})
	}
}

// TestTheFullRungStepsDownForAnyFailureButTheProcessorsOwn: the card decodes there, so a decode
// error can be the card's. A damaged source still steps down; a full disk, a refused write, a
// missing source or refused settings does not.
func TestTheFullRungStepsDownForAnyFailureButTheProcessorsOwn(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		steps bool
	}{
		{"the card cannot decode the file", []string{"[h264_qsv @ 0x55] Error while decoding stream #0:0: Invalid argument"}, true},
		{"a damaged source", []string{"[h264 @ 0x55] decode_slice_header error"}, true},
		{"a full disk", []string{"No space left on device"}, false},
		{"refused settings", []string{"Quality-based encoding not supported"}, false},
		{"an unwritable output", []string{"Permission denied"}, false},
		{"a missing source", []string{"No such file or directory"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, m, _, _ := ladderRun(t, "", pickRungs(fullRung()), []fake.RunScript{
				failRun(c.lines...),
				{},
			})
			if c.steps {
				if res.Outcome != flow.OutcomeSmaller {
					t.Fatalf("outcome = %q (%s: %s), want the next rung to convert it", res.Outcome, res.Reason, res.Message)
				}
				if n := len(m.Argvs()); n != 2 {
					t.Errorf("ran %d encodes, want the full rung then the processor", n)
				}
				return
			}
			if res.Outcome != flow.OutcomeFatal {
				t.Fatalf("outcome = %q, want a failure the ladder does not move past", res.Outcome)
			}
			if n := len(m.Argvs()); n != 1 {
				t.Errorf("ran %d encodes, want one: the processor would hit this too", n)
			}
		})
	}
}

// TestTheHybridRungStepsDownOnlyForEncoderFailures: off the full rung only an encoder or ffmpeg
// failure steps down; a damaged source is not blamed on the card.
func TestTheHybridRungStepsDownOnlyForEncoderFailures(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		steps bool
	}{
		{"an encoder that cannot run", []string{"Unknown encoder 'hevc_qsv'"}, true},
		{"an encode that failed for no coded reason", []string{"some new failure"}, true},
		{"a damaged source", []string{"Invalid data found when processing input"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, m, _, _ := ladderRun(t, "", pickRungs(hybridRung()), []fake.RunScript{failRun(c.lines...), {}})
			if c.steps {
				if res.Outcome != flow.OutcomeSmaller {
					t.Fatalf("outcome = %q (%s: %s), want the processor to convert it", res.Outcome, res.Reason, res.Message)
				}
				if n := len(m.Argvs()); n != 2 {
					t.Errorf("ran %d encodes, want the hybrid then the processor", n)
				}
				return
			}
			if res.Outcome != flow.OutcomeFatal {
				t.Fatalf("outcome = %q, want the damaged-source failure", res.Outcome)
			}
			if n := len(m.Argvs()); n != 1 {
				t.Errorf("ran %d encodes, want one: the card is not blamed for a damaged source", n)
			}
		})
	}
}

// TestStopModeNeverReachesTheProcessor: ifGpuFails: stop ends the run with plain words and the
// original untouched (L-HW-5).
func TestStopModeNeverReachesTheProcessor(t *testing.T) {
	stop := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"stop"}`
	res, m, sf, _ := ladderRun(t, stop, pickRungs(hybridRung()), []fake.RunScript{
		failRun("[hevc_qsv @ 0x55] Error creating a MFX session: -9."),
		{},
	})
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.gpu_stopped" {
		t.Fatalf("result = %+v, want the stop", res)
	}
	want := "Intel Quick Sync (hevc_qsv) failed: [hevc_qsv @ 0x55] Error creating a MFX session: -9. " +
		"This step stops instead of using the processor, so the original was left as it is."
	if res.Message != want {
		t.Errorf("message = %q, want %q", res.Message, want)
	}
	if n := len(m.Argvs()); n != 1 {
		t.Errorf("ran %d encodes, want one: stop never reaches the processor", n)
	}
	if sf.placedTo != "" {
		t.Errorf("placed the new file at %q; want the original left as it is", sf.placedTo)
	}
}

// TestStopModeStillStepsDownOnTheCard: stopping means never using the processor, not giving up
// after the first card rung — the hybrid rung is still the same card (L-HW-5).
func TestStopModeStillStepsDownOnTheCard(t *testing.T) {
	stop := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"stop"}`
	res, m, _, bus := ladderRun(t, stop, pickRungs(fullRung(), hybridRung()), []fake.RunScript{
		failRun("Unknown encoder 'hevc_qsv'"),
		{},
	})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the hybrid rung to convert it", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 2 {
		t.Errorf("ran %d encodes, want the full rung then the hybrid", n)
	}
	for _, line := range said(bus, events.KindWarning) {
		if strings.Contains(line, "processor instead") {
			t.Errorf("the log says %q; the hybrid rung is still the card, not the processor", line)
		}
	}
}

// TestStopModeWithNoCardLeavesTheOriginalAlone: a step set to stop does not convert on the
// processor when no card can take the file, and says why (L-HW-9).
func TestStopModeWithNoCardLeavesTheOriginalAlone(t *testing.T) {
	stop := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"stop"}`
	res, m, sf, _ := ladderRun(t, stop, pickReason("Intel Quick Sync (hevc_qsv) did not pass the 10-bit test"), nil)
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.gpu_unavailable" {
		t.Fatalf("result = %+v, want the no-card stop", res)
	}
	want := "No graphics card can convert this file: Intel Quick Sync (hevc_qsv) did not pass the 10-bit test. " +
		"This step stops instead of using the processor, so the original was left as it is."
	if res.Message != want {
		t.Errorf("message = %q, want %q", res.Message, want)
	}
	if n := len(m.Argvs()); n != 0 {
		t.Errorf("ran %d encodes, want none", n)
	}
	if sf.placedTo != "" {
		t.Errorf("placed the new file at %q; want nothing placed", sf.placedTo)
	}
}

// TestTheProcessorReasonIsInTheLog is L-HW-9: a job the card cannot take converts on the
// processor, and the job log says why.
func TestTheProcessorReasonIsInTheLog(t *testing.T) {
	res, m, _, bus := ladderRun(t, "", pickReason("the graphics card has not been tested yet"), []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "libx265") {
		t.Fatalf("ran %v, want one encode on the processor", m.Argvs())
	}
	want := "Converting on the processor: the graphics card has not been tested yet."
	if got := said(bus, events.KindWarning); len(got) != 1 || got[0] != want {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

// TestTheResultCheckRunsOnACardOutput: the #861 check reads a card's output exactly as it reads
// the processor's — the same picture, audio and subtitles wanted from it.
func TestTheResultCheckRunsOnACardOutput(t *testing.T) {
	res, m, sf, _ := ladderRun(t, "", pickRungs(hybridRung()), []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "hevc_qsv") {
		t.Fatalf("ran %v, want one encode on the card", m.Argvs())
	}
	if !sf.gotWant.Video.Compare || sf.gotWant.Video.Width != 1920 || sf.gotWant.Video.Height != 1080 {
		t.Errorf("verify want = %+v, want the plan's 1920×1080 picture", sf.gotWant.Video)
	}
	if len(sf.gotWant.Audio) != 2 || sf.gotWant.Audio[0].Language != "eng" || sf.gotWant.Audio[1].Language != "ger" {
		t.Errorf("verify want audio = %+v, want eng and ger", sf.gotWant.Audio)
	}
	if len(sf.gotWant.SubtitleLanguages) != 1 || sf.gotWant.SubtitleLanguages[0] != "eng" {
		t.Errorf("verify want subtitles = %v, want eng", sf.gotWant.SubtitleLanguages)
	}
}

// TestUseGpuOffSkipsThePicker: a step whose graphics card choice is off never asks the picker, and
// the job runs on the processor.
func TestUseGpuOffSkipsThePicker(t *testing.T) {
	off := `{"format":"hevc","quality":3,"useGpu":false,"ifGpuFails":"cpu"}`
	calls := 0
	pick := func(flow.Want) (flow.Attempt, error) {
		calls++
		return flow.Attempt{Rungs: []encode.Rung{hybridRung()}, Line: qsvLine}, nil
	}
	res, m, _, _ := ladderRun(t, off, pick, []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if calls != 0 {
		t.Errorf("the picker was asked %d times; want never with useGpu off", calls)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "libx265") {
		t.Errorf("ran %v, want one encode on the processor", m.Argvs())
	}
}

// TestACardRungBuildRefusesIsSkipped: a rung Build cannot make (the plan needs the processor's
// frames) is passed over with a note, and the next rung still converts the file (L-HW-11).
func TestACardRungBuildRefusesIsSkipped(t *testing.T) {
	// A frame-rate change needs the processor's frames, so Build refuses the full pipeline.
	withFPS := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"cpu","fps":30}`
	res, m, _, bus := ladderRun(t, withFPS, pickRungs(fullRung(), hybridRung()), []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the hybrid rung to convert it", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 {
		t.Errorf("ran %d encodes, want one: the full rung was skipped", n)
	}
	if got := strings.Join(said(bus, events.KindWarning), "\n"); !strings.Contains(got, "cannot run this file") {
		t.Errorf("warnings = %q, want the note about the skipped rung", got)
	}
}

// TestABitrateJobConvertsOnTheCard: a set bitrate goes to the card encoder as its rate flags (L-HW-10), so a card
// that passed its tests converts the file with the number the person chose, and the processor is not run.
func TestABitrateJobConvertsOnTheCard(t *testing.T) {
	vbr := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"cpu","rateControl":"vbr","bitrateLevel":"custom","avgMbps":4,"maxMbps":6}`
	res, m, _, bus := ladderRun(t, vbr, qsvPicker(), []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the card to convert it", res.Outcome, res.Reason, res.Message)
	}
	argv := strings.Join(m.Argvs()[0], " ")
	if n := len(m.Argvs()); n != 1 || !strings.Contains(argv, "hevc_qsv") || strings.Contains(argv, "libx265") {
		t.Fatalf("ran %v, want one encode on the card", m.Argvs())
	}
	if !strings.Contains(argv, "-maxrate:v:0 6000k") || !strings.Contains(argv, "-b:v:0 4000k") {
		t.Errorf("argv = %s, want the chosen average and at-most", argv)
	}
	if got := said(bus, events.KindWarning); len(got) != 0 {
		t.Errorf("warnings = %q, want none", got)
	}
}

// TestABitrateJobStopsWhenTheStepDoes: with no card to take a set bitrate, ifGpuFails: stop stops with the plain
// reason and leaves the original alone, rather than failing with plan wording (B1, #880).
func TestABitrateJobStopsWhenTheStepDoes(t *testing.T) {
	vbrStop := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"stop","rateControl":"vbr","bitrateLevel":"custom","avgMbps":4,"maxMbps":6}`
	res, m, sf, _ := ladderRun(t, vbrStop, pickReason("no graphics card passed its tests"), nil)
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.gpu_unavailable" {
		t.Fatalf("result = %+v, want the no-card stop", res)
	}
	if n := len(m.Argvs()); n != 0 {
		t.Errorf("ran %d encodes, want none", n)
	}
	if sf.placedTo != "" {
		t.Errorf("placed the new file at %q; want the original left as it is", sf.placedTo)
	}
}

// TestACardRungWithABitrateConvertsOnTheCard: a hybrid card rung takes a set bitrate through its own flags, so the
// card converts the file and the processor does not run.
func TestACardRungWithABitrateConvertsOnTheCard(t *testing.T) {
	vbr := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"cpu","rateControl":"vbr","bitrateLevel":"custom","avgMbps":4,"maxMbps":6}`
	res, m, _, _ := ladderRun(t, vbr, pickRungs(hybridRung()), []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the card to convert it", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "hevc_qsv") {
		t.Fatalf("ran %v, want one encode on the card", m.Argvs())
	}
}

// TestStopModeWithoutAPickerSaysThereIsNoCard: a worker with no detector at all is the same answer
// as one whose picker found no card, not the generic "no encoder could convert" (N2, #880).
func TestStopModeWithoutAPickerSaysThereIsNoCard(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	wantPath := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, wantPath: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	rev := starterFlow(t)
	rev.Steps[0].Settings = json.RawMessage(`{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"stop"}`)
	env := newEnv(m, sf, bus, rev, &bytes.Buffer{})
	env.Pick = nil // a worker whose detector could not be built
	res := flow.Run(context.Background(), runInput(t, root, src), env)
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.gpu_unavailable" {
		t.Fatalf("result = %+v, want the no-card stop", res)
	}
	want := "No graphics card can convert this file: no graphics card detector is running. " +
		"This step stops instead of using the processor, so the original was left as it is."
	if res.Message != want {
		t.Errorf("message = %q, want %q", res.Message, want)
	}
	if n := len(m.Argvs()); n != 0 {
		t.Errorf("ran %d encodes, want none", n)
	}
	if sf.placedTo != "" {
		t.Errorf("placed the new file at %q; want the original left as it is", sf.placedTo)
	}
}

// writingMedia is fake.Media that also leaves bytes in the file the command writes, the way a real
// encoder leaves a partial file behind; it records each rung's starting size.
type writingMedia struct {
	fake.Media
	write int
	sizes []int64
}

func (m *writingMedia) Run(ctx context.Context, argv []string, onProgress func(media.Progress)) (media.Result, error) {
	out := argv[len(argv)-1]
	if st, err := os.Stat(out); err == nil {
		m.sizes = append(m.sizes, st.Size())
	}
	if err := os.WriteFile(out, bytes.Repeat([]byte("x"), m.write), 0o600); err != nil {
		return media.Result{}, err
	}
	return m.Media.Run(ctx, argv, onProgress)
}

// A card family paused after repeated failures is passed over like a card that cannot take the file: the processor
// converts it, and the job log says which encoder and until when, in pause.go's words.
func TestTheProcessorConvertsWhenTheCardIsPaused(t *testing.T) {
	ans := hw.Answer{Devices: []hw.DeviceRecord{{
		Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"},
		Decode:    true, Scale: true,
	}}}
	until := time.Date(2026, 11, 27, 14, 5, 0, 0, time.Local)
	pick := func(w flow.Want) (flow.Attempt, error) {
		return flow.PickFromAnswer(ans, w, func(encode.Family) (time.Time, bool) { return until, true }), nil
	}
	res, m, _, bus := ladderRun(t, "", pick, []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "libx265") {
		t.Fatalf("ran %v, want one encode on the processor", m.Argvs())
	}
	want := "Converting on the processor: hevc_qsv is paused until 14:05 after repeated failures."
	if got := said(bus, events.KindWarning); len(got) != 1 || got[0] != want {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

// A card that can take the file does not hide why another was passed over: the paused family is named in the job log
// (a note, since the job still converts on the card).
func TestThePausedCardIsNamedWhenAnotherCardTakesTheFile(t *testing.T) {
	ans := hw.Answer{Devices: []hw.DeviceRecord{
		{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Decode: true, Scale: true},
		{Candidate: hw.Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc"}, Decode: true, Scale: true},
	}}
	until := time.Date(2026, 11, 27, 14, 5, 0, 0, time.Local)
	pick := func(w flow.Want) (flow.Attempt, error) {
		return flow.PickFromAnswer(ans, w, func(f encode.Family) (time.Time, bool) { return until, f == encode.FamilyQSV }), nil
	}
	res, m, _, bus := ladderRun(t, "", pick, []fake.RunScript{{}})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if n := len(m.Argvs()); n != 1 || !strings.Contains(strings.Join(m.Argvs()[0], " "), "hevc_nvenc") {
		t.Fatalf("ran %v, want one encode on the NVIDIA card", m.Argvs())
	}
	want := "hevc_qsv is paused until 14:05 after repeated failures"
	for _, n := range said(bus, events.KindNote) {
		if n == want {
			return
		}
	}
	t.Errorf("notes = %q, want %q among them", said(bus, events.KindNote), want)
}

// A failed encode's reason is said once, as the run's end under the failed step, and the failure card gets
// a sentence a person can read. ffmpeg's own words stay in the log; the failed step's end says only that
// the step failed, so the same text is not written three times.
func TestAnEncoderFailureIsSaidOnceAndInPlainWords(t *testing.T) {
	const last = "encoded 189 frames in 5.25s (35.99 fps), 3654.90 kb/s, Avg QP:27.79"
	raw := "run ffmpeg: ffmpeg exited with code 1: x265 [info]: HEVC encoder version 3.5\n" + last
	res, _, _, bus := ladderRun(t, "", processorRungs(), []fake.RunScript{
		failRun("x265 [info]: HEVC encoder version 3.5", last),
	})
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.failed" {
		t.Fatalf("result = %+v, want a fatal encode.failed", res)
	}
	want := "The video encoder stopped unexpectedly (ffmpeg exit 1)."
	if res.Message != want {
		t.Errorf("message = %q, want the sentence %q", res.Message, want)
	}

	// The failed step ends failed with the step's own line, not the reason again.
	var failedEnd *events.Event
	var label string
	for i, e := range bus.all() {
		if e.Kind == events.KindDecision && e.StepID == "video" {
			label = e.Message
		}
		if e.Kind == events.KindStepEnd && e.Level == events.LevelError {
			failedEnd = &bus.all()[i]
		}
	}
	if failedEnd == nil || failedEnd.StepID != "video" {
		t.Fatalf("failed step ends = %+v, want the Video step's", failedEnd)
	}
	if label == "" || failedEnd.Message != label {
		t.Errorf("failed step end says %q, want the step's own line %q", failedEnd.Message, label)
	}

	// The run's end carries ffmpeg's words, under the step that failed, and nothing else repeats them.
	var runEnds []events.Event
	repeats := 0
	for _, e := range bus.all() {
		if e.Kind == events.KindRunEnd {
			runEnds = append(runEnds, e)
		}
		if e.Message == raw {
			repeats++
		}
	}
	if len(runEnds) != 1 {
		t.Fatalf("run ends = %+v, want one", runEnds)
	}
	if runEnds[0].Message != raw {
		t.Errorf("run end = %q, want ffmpeg's own words %q", runEnds[0].Message, raw)
	}
	if runEnds[0].StepID != "video" || runEnds[0].StepIndex != 1 {
		t.Errorf("run end step = %q/%d, want the failed Video step", runEnds[0].StepID, runEnds[0].StepIndex)
	}
	if repeats != 1 {
		t.Errorf("ffmpeg's words appear %d times, want once (the run's end)", repeats)
	}
}

// An encoder's stderr line is read at its own level: x265's "[info]" lines are detail, not errors, so a
// single failure does not fill the step's block with twenty-two "errors".
func TestEncoderStderrLinesKeepTheirOwnLevel(t *testing.T) {
	lines := []string{
		"x265 [info]: HEVC encoder version 3.5",
		"x265 [info]: build info [Linux][GCC 12.2.0]",
		"[libx265 @ 0x55] [warning] some setting was ignored",
		"Conversion failed!",
	}
	_, _, _, bus := ladderRun(t, "", processorRungs(), []fake.RunScript{failRun(lines...)})
	levelOf := map[string]events.Level{}
	for _, e := range bus.all() {
		if e.Kind == events.KindError {
			levelOf[e.Message] = e.Level
		}
	}
	for _, line := range lines[:2] {
		if got, ok := levelOf[line]; !ok || got != events.LevelInfo {
			t.Errorf("%q = %q (present %v), want info: the tool's own level", line, got, ok)
		}
	}
	if got := levelOf[lines[2]]; got != events.LevelWarn {
		t.Errorf("%q = %q, want warning: the tool's own level", lines[2], got)
	}
	if got := levelOf[lines[3]]; got != events.LevelError {
		t.Errorf("%q = %q, want error: a line with no level of its own is the failure", lines[3], got)
	}
}

// A run that failed still knows how big the original was: the size comes from the scan, before any step
// works, so the failure card's "before" is not 0.
func TestAFailedRunStillKnowsTheOriginalsSize(t *testing.T) {
	res, _, _, _ := ladderRun(t, "", processorRungs(), []fake.RunScript{failRun("Conversion failed!")})
	if res.Outcome != flow.OutcomeFatal {
		t.Fatalf("result = %+v, want a fatal run", res)
	}
	if res.SizeBefore == 0 {
		t.Errorf("size before = 0; want the scanned original's size")
	}
}

// An encode killed by a signal (OOM, SIGKILL) stopped unexpectedly; it did not fail to start, so the
// sentence must not say it "did not run".
func TestAKilledEncoderStoppedUnexpectedly(t *testing.T) {
	res, _, _, _ := ladderRun(t, "", processorRungs(), []fake.RunScript{{
		Result: media.Result{ExitCode: -1, KeyLines: []string{"signal: killed"}},
		Err:    fmt.Errorf("run ffmpeg: signal: killed"),
	}})
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.failed" {
		t.Fatalf("result = %+v, want a fatal encode.failed", res)
	}
	if want := "The video encoder stopped unexpectedly (killed)."; res.Message != want {
		t.Errorf("message = %q, want %q", res.Message, want)
	}
}

// processorRungs is a picker that offers only the processor, so a failing encode ends the run with
// encode.failed instead of stepping down a ladder.
func processorRungs() func(flow.Want) (flow.Attempt, error) {
	return pickRungs(encode.Rung{Encoder: "libx265", Family: encode.FamilyCPU})
}

// The result check is told which encoder wrote the file, so it judges the picture at that encoder's floor (K4). Each
// case runs the ladder and reads the encoder the check received.
func TestTheCheckGetsTheEncoderThatWroteTheFile(t *testing.T) {
	cases := []struct {
		name string
		pick func(flow.Want) (flow.Attempt, error)
		runs []fake.RunScript
		want string
	}{
		{"a card rung that succeeds", pickRungs(fullRung()), []fake.RunScript{{}}, "hevc_qsv"},
		{"a card rung that fails and the processor finishes", pickRungs(fullRung(), hybridRung()),
			[]fake.RunScript{
				failRun("[hevc_qsv @ 0x55] Error creating a MFX session: -9."),
				failRun("[hevc_qsv @ 0x55] Error creating a MFX session: -9."),
				{},
			}, "libx265"},
		{"a run with no card", pickReason("the graphics card has not been tested yet"), []fake.RunScript{{}}, "libx265"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, _, sf, _ := ladderRun(t, "", c.pick, c.runs)
			if res.Outcome != flow.OutcomeSmaller {
				t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
			}
			if got := sf.gotWant.Video.Encoder; got != c.want {
				t.Errorf("check got encoder %q, want %q (the rung that wrote the file)", got, c.want)
			}
		})
	}
}
