// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	_ "github.com/PeiceOfToast/shrink-your-shit/internal/flow/steps"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// recorder is an events.Bus that keeps what it is given.
type recorder struct {
	mu  sync.Mutex
	got []events.Event
}

func (r *recorder) Emit(e events.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, e)
	return nil
}

func (r *recorder) all() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Event(nil), r.got...)
}

// fakeSafety is the file boundary without a file system surprise: it stages a folder with a small
// output, answers Verify from the test, and places by moving the staged file.
type fakeSafety struct {
	// placedMode and placedGID are the staged file's permission bits and group when Place took it.
	placedMode os.FileMode
	placedGID  int
	verify     safety.Verdict
	verifyE    error
	// source answers CheckSource. Its zero value passes: a fake that says nothing about the
	// original does not refuse it.
	source  safety.Verdict
	sourceE error
	stageE  error
	placeE  error
	// placeLeftBehind makes Place behave like the link fallback: the final name exists (a hard link),
	// the staged copy stays, and the error is ErrSourceLeftBehind.
	placeLeftBehind bool
	// placeAs is the name Place used instead of the one it was given, the way the real Place bumps
	// to "name (2).ext" when that name was taken between FreeName and the placement.
	placeAs string
	// beforePlace runs at the start of Place, so a test can change the world in the instant between
	// the sidecar files going in and the new file: a file appearing, another seat replacing one.
	beforePlace func()

	gotWant     safety.Want
	gotRecorder safety.Recorder
	staged      []safety.Staged
	placedTo    string
	sourceCalls int
	gotSource   media.Info
	// The result check's call: which file it read, and the original's probe it checked it against.
	verifyCalls int
	gotVerify   safety.Staged
	gotVerifyAt media.Info
}

func (f *fakeSafety) Stage(base, dst string, _ int64) (safety.Staged, error) {
	if f.stageE != nil {
		return safety.Staged{}, f.stageE
	}
	dir := base
	if dir == "" {
		dir = filepath.Dir(dst)
	}
	folder, err := os.MkdirTemp(dir, ".out.*.syp-tmp")
	if err != nil {
		return safety.Staged{}, err
	}
	path := filepath.Join(folder, "out"+filepath.Ext(dst))
	if err := os.WriteFile(path, []byte("encoded"), 0o600); err != nil {
		os.RemoveAll(folder)
		return safety.Staged{}, err
	}
	st := safety.Staged{Folder: folder, Path: path}
	f.staged = append(f.staged, st)
	return st, nil
}

func (f *fakeSafety) Verify(ctx context.Context, c safety.Checker, rec safety.Recorder, st safety.Staged, src media.Info, want safety.Want, timeout time.Duration) (safety.Verdict, error) {
	f.gotRecorder = rec
	f.gotWant = want
	f.verifyCalls++
	f.gotVerify = st
	f.gotVerifyAt = src
	return f.verify, f.verifyE
}

func (f *fakeSafety) CheckSource(ctx context.Context, c safety.Checker, rec safety.Recorder, path string, src media.Info, timeout time.Duration) (safety.Verdict, error) {
	f.sourceCalls++
	f.gotSource = src
	f.gotRecorder = rec
	if f.sourceE != nil {
		return safety.Verdict{}, f.sourceE
	}
	if !f.source.OK && f.source.Code == "" {
		return safety.Verdict{OK: true}, nil
	}
	return f.source, nil
}

func (f *fakeSafety) Place(ctx context.Context, st safety.Staged, final string) (string, error) {
	if f.beforePlace != nil {
		f.beforePlace()
	}
	if f.placeLeftBehind {
		if err := os.Link(st.Path, final); err != nil {
			return "", err
		}
		f.placedTo = final
		return final, safety.ErrSourceLeftBehind
	}
	if f.placeAs != "" {
		if err := os.WriteFile(f.placeAs, []byte("encoded"), 0o600); err != nil {
			return "", err
		}
		f.placedTo = f.placeAs
		return f.placeAs, os.RemoveAll(st.Folder)
	}
	if f.placeE != nil {
		return "", f.placeE
	}
	f.placedTo = final
	if fi, err := os.Stat(st.Path); err == nil {
		f.placedMode = fi.Mode().Perm()
	}
	if _, gid, ok := fsx.Owner(st.Path); ok {
		f.placedGID = gid
	}
	return final, os.RemoveAll(st.Folder)
}

// starterFlow is the fixed starter, decoded through the real steps.
func starterFlow(t *testing.T) flow.Flow {
	t.Helper()
	s, ok := flow.StarterByID("shrink-videos")
	if !ok {
		t.Fatal("no shrink-videos starter")
	}
	return s.Flow
}

// libraryFile writes a source file in a fresh library folder and describes it the way the scan
// would: 1080p H.264, Matroska with one audio and one subtitle stream.
func libraryFile(t *testing.T, name, codec string) (root, src string, info media.Info) {
	t.Helper()
	root = t.TempDir()
	src = filepath.Join(root, name)
	if err := os.WriteFile(src, bytes.Repeat([]byte("source"), 100), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	info = media.Info{
		Path:      src,
		Format:    media.Format{Names: []string{"matroska", "webm"}, Duration: 60 * time.Second},
		Video:     []media.VideoTrack{{Index: 0, Codec: codec, Width: 1920, Height: 1080, BitDepth: 8}},
		Audio:     []media.AudioTrack{{Index: 1, Codec: "eac3", Language: "eng"}, {Index: 2, Codec: "aac", Language: "ger"}},
		Subtitles: []media.SubtitleTrack{{Index: 3, Codec: "subrip", Language: "eng"}},
	}
	return root, src, info
}

// runInput describes one libraryFile the way the worker would.
func runInput(t *testing.T, root, src string) flow.RunInput {
	st, _ := os.Stat(src)
	return flow.RunInput{
		JobID: 42, Attempt: 1, LibraryID: "Movies", WorkerID: "local",
		WorkflowID: 7, Revision: 1,
		LibraryRoot: root, Source: src,
		Size: st.Size(), MTime: st.ModTime(),
		FileID: fileID(t, src),
	}
}

func fileID(t *testing.T, path string) string {
	t.Helper()
	id, err := fsx.FileID(path)
	if err != nil {
		t.Fatalf("file id: %v", err)
	}
	return id
}

// newEnv is an Env whose services are the fakes and whose clock and sleep do nothing but what a
// test says.
func newEnv(m media.Media, sf *fakeSafety, bus *recorder, rev flow.Flow, raw *bytes.Buffer) flow.Env {
	// A nil buffer means no raw file; the interface must be nil too, not a typed nil that panics on Write.
	var rawOut io.Writer
	if raw != nil {
		rawOut = raw
	}
	return flow.Env{
		Media: m, Safety: sf, Pick: flow.ProcessorPick,
		LoadRevision: func(ctx context.Context, id int64, r int) (flow.Flow, error) { return rev, nil },
		Bus:          bus, Raw: rawOut,
		Now:        func() time.Time { return time.Unix(0, 0) },
		Sleep:      func(time.Duration) {},
		AppVersion: "test",
	}
}

// frameKinds is a run's event frame by kind, with step ids for the step events.
func frameKinds(evs []events.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		s := string(e.Kind)
		if e.StepID != "" {
			s += ":" + e.StepID
		}
		out = append(out, s)
	}
	return out
}

func TestRunGoodRunEventFrame(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	// The check probes the placed file too, so the fake answers for it.
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	var raw bytes.Buffer
	env := newEnv(m, sf, bus, starterFlow(t), &raw)
	env.SafetyLog = safety.Recorder{JobID: 42} // the engine must hand it to the check
	res := flow.Run(context.Background(), runInput(t, root, src), env)

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if res.OutputPath != want {
		t.Errorf("output = %q, want %q", res.OutputPath, want)
	}
	if res.SizeBefore != 600 || res.SizeAfter >= res.SizeBefore {
		t.Errorf("sizes = %d -> %d, want the encoded file", res.SizeBefore, res.SizeAfter)
	}

	// The run's work lines carry the step they happened in: the encoder note and the command are the
	// encode's, the size, the move and the probe of the placed file are the save's.
	expected := []string{
		"run_start", "probe",
		"step_start:video", "decision:video",
		"step_start:audio", "decision:audio",
		"step_start:save", "decision:save",
		"note:video", "command:video", "size:save", "move:save", "probe:save",
		"step_end:video", "step_end:audio", "step_end:save", "run_end",
	}
	if got := frameKinds(bus.all()); strings.Join(got, ",") != strings.Join(expected, ",") {
		t.Errorf("event frame =\n%v\nwant\n%v", got, expected)
	}
	// The processor-only run says what encodes: one line, once, before the command.
	var said []string
	for _, e := range bus.all() {
		if e.Kind == events.KindNote {
			said = append(said, e.Message)
		}
	}
	if len(said) != 1 || !strings.HasPrefix(said[0], "Encoding on the processor (") {
		t.Errorf("encoder lines = %q, want one 'Encoding on the processor (...)' line", said)
	}
	// Every event the log shows has a sentence: the step, probe, command and size lines are never empty.
	for _, e := range bus.all() {
		switch e.Kind {
		case events.KindStepStart, events.KindProbe, events.KindCommand, events.KindSize:
			if e.Message == "" {
				t.Errorf("%s event has no message", e.Kind)
			}
		}
		switch {
		case e.Kind == events.KindStepStart && e.StepIndex == 1 && !strings.HasPrefix(e.Message, "1. "):
			t.Errorf("first step line = %q, want it numbered 1.", e.Message)
		case e.Kind == events.KindProbe && !strings.Contains(e.Message, "H.264"):
			t.Errorf("probe line = %q, want the codec", e.Message)
		case e.Kind == events.KindSize && !strings.Contains(e.Message, "→"):
			t.Errorf("size line = %q, want before → after", e.Message)
		}
	}
	if sf.gotRecorder.JobID != 42 {
		t.Errorf("check recorder = %+v, want the job's", sf.gotRecorder)
	}
	if sf.gotWant.Audio[0].Language != "eng" || sf.gotWant.Audio[1].Language != "ger" ||
		sf.gotWant.SubtitleLanguages[0] != "eng" || len(sf.gotWant.SubtitleLanguages) != 1 {
		t.Errorf("verify want = %+v, want eng/ger audio and eng subtitles", sf.gotWant)
	}

	// The command is the built argv with ffmpeg in front, writing the staged file rather than the
	// destination; the staged folder is gone once it is placed.
	run := m.Argvs()
	if len(run) != 1 || run[0][0] != "ffmpeg" || run[0][len(run[0])-1] != sf.staged[0].Path {
		t.Errorf("argv = %v, want the staged file last", run)
	}
	if !strings.Contains(sf.staged[0].Path, ".syp-tmp") {
		t.Errorf("staged path = %q, want a staging folder", sf.staged[0].Path)
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder %s still there", sf.staged[0].Folder)
	}
}

// TestRunConvertedATrackTheFileTypeCannotHold is the file-dependent case the check cannot see:
// Audio copies, so the flow's container rule passes, but the source's Opus track cannot go into
// MP4. The run converts the track to E-AC-3 instead (L-AUD-10) and says so in the job log as a
// plain warning; it does not fail on a check nobody could pass, and it does not drop the track.
func TestRunConvertedATrackTheFileTypeCannotHold(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	info.Audio = []media.AudioTrack{{Index: 1, Codec: "opus", Language: "eng"}}
	want := filepath.Join(root, "clip-shrunk.mp4")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	rev := starterFlow(t)
	rev.Steps[2].Settings = json.RawMessage(`{"container":"mp4","where":"next_to","nameSuffix":"shrunk"}`)
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, rev, nil))

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	warned := false
	for _, e := range bus.all() {
		if e.Level == events.LevelError {
			t.Errorf("error event %q: a stream the file type cannot hold is a warning, not a failure", e.Message)
		}
		if e.Kind == events.KindWarning && e.Message == "audio stream #1 (opus) is converted to eac3: MP4 cannot hold Opus" {
			warned = e.Level == events.LevelWarn
		}
	}
	if !warned {
		t.Errorf("events = %v, want the plain sentence about the converted Opus track", frameKinds(bus.all()))
	}
	argvs := m.Argvs()
	if len(argvs) == 0 || !strings.Contains(strings.Join(argvs[0], " "), "-c:a:0 eac3") {
		t.Errorf("argv = %v, want the Opus track written as E-AC-3", argvs)
	}
}

// TestRunSubtitleLineSitsUnderTheAudioStep is the user's file: one audio track and 35 subtitles.
// The Audio step's decision stays about the audio, and the subtitle sentence is its own plain line
// carrying the Audio step, so the log places it in that step's section. The counts are the
// subtitles' own, never the audio's ("Dropping 34 of 1 subtitles" was the bug).
func TestRunSubtitleLineSitsUnderTheAudioStep(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	info.Audio = info.Audio[:1]
	info.Subtitles = []media.SubtitleTrack{{Index: 3, Codec: "subrip", Language: "eng"}}
	for i := 4; i <= 37; i++ {
		info.Subtitles = append(info.Subtitles, media.SubtitleTrack{Index: i, Codec: "subrip", Language: "ger"})
	}
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	rev := starterFlow(t)
	rev.Steps[1].Settings = json.RawMessage(`{"format":"copy","channels":"source","subtitles":"my_languages","subtitleLanguages":["eng"],"allLanguages":true}`)
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, rev, nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the subtitles dropped and the file saved", res.Outcome, res.Reason, res.Message)
	}

	wantLine := "Keeping 1 of 35 subtitles; dropping 34 (not in your languages)"
	decision := ""
	found := false
	for _, e := range bus.all() {
		if e.Kind == events.KindDecision && e.StepID == "audio" {
			decision = e.Message
		}
		if e.Kind == events.KindNote && e.Message == wantLine {
			found = true
			if e.StepID != "audio" || e.StepName != "Audio" || e.StepIndex != 2 {
				t.Errorf("subtitle line step = %q/%q/%d, want the Audio step", e.StepID, e.StepName, e.StepIndex)
			}
			if e.Level != events.LevelInfo {
				t.Errorf("subtitle line level = %q, want info (it is not a warning)", e.Level)
			}
		}
	}
	if !found {
		t.Errorf("events = %v, want %q as its own note under the Audio step", frameKinds(bus.all()), wantLine)
	}
	if decision != "Audio copied as is" {
		t.Errorf("audio decision = %q, want the audio's own sentence", decision)
	}
}

func TestRunSkipsWhenEveryStepSaysNothing(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "hevc")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSkip || res.Reason != "flow.nothing" {
		t.Fatalf("result = %+v, want skip flow.nothing", res)
	}
	if len(m.Argvs()) != 0 {
		t.Errorf("ran ffmpeg for a file with nothing to do")
	}
	if sf.sourceCalls != 0 {
		t.Errorf("source check ran %d times for a file with no work", sf.sourceCalls)
	}
}

func TestRunRechecksTheFile(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, root, src string) flow.RunInput
		reason string
	}{
		{
			name: "gone",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				in := runInput(t, root, src)
				os.Remove(src)
				return in
			},
			reason: "file.gone",
		},
		{
			name: "linked",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				in := runInput(t, root, src)
				link := filepath.Join(root, "link.mkv")
				if err := os.Symlink(src, link); err != nil {
					t.Skipf("no symlinks here: %v", err)
				}
				in.Source = link
				return in
			},
			reason: "file.linked",
		},
		{
			name: "outside the library",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				other := t.TempDir()
				out := filepath.Join(other, "elsewhere.mkv")
				if err := os.WriteFile(out, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				in := runInput(t, root, src)
				in.Source = out
				return in
			},
			reason: "file.outside_library",
		},
		{
			name: "our own staging",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				dir := filepath.Join(root, ".clip.123.syp-tmp")
				os.MkdirAll(dir, 0o755)
				own := filepath.Join(dir, "out.mkv")
				os.WriteFile(own, []byte("x"), 0o600)
				in := runInput(t, root, src)
				in.Source = own
				return in
			},
			reason: "file.ours",
		},
		{
			name: "shared by a hard link",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				in := runInput(t, root, src)
				if err := os.Link(src, filepath.Join(root, "other-name.mkv")); err != nil {
					t.Skipf("no hard links here: %v", err)
				}
				return in
			},
			reason: "file.shared",
		},
		{
			name: "replaced since the scan",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				in := runInput(t, root, src)
				in.FileID = "1:999999" // not this file's id
				return in
			},
			reason: "file.changed",
		},
		{
			name: "changed since the scan",
			setup: func(t *testing.T, root, src string) flow.RunInput {
				in := runInput(t, root, src)
				in.Size++
				return in
			},
			reason: "file.changed",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, src, info := libraryFile(t, "clip.mkv", "h264")
			_ = info
			in := c.setup(t, root, src)
			res := flow.Run(context.Background(), in,
				newEnv(&fake.Media{}, &fakeSafety{}, &recorder{}, starterFlow(t), nil))
			if res.Outcome != flow.OutcomeSkip || res.Reason != c.reason {
				t.Errorf("result = %+v, want skip %s", res, c.reason)
			}
		})
	}
}

// TestRunConvertsAFileWhoseMountChangedNumber: a library on a network mount gets a new device number
// every time it is mounted (NFS, SMB and FUSE do). The scan's id and the file's id then differ in the
// device part while the inode, size and mtime are the same, and that is the same file: the run goes on
// and converts it instead of skipping it as replaced.
func TestRunConvertsAFileWhoseMountChangedNumber(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	in := runInput(t, root, src)
	_, inode, ok := strings.Cut(in.FileID, ":")
	if !ok {
		t.Fatalf("file id %q has no inode part", in.FileID)
	}
	in.FileID = "1:" + inode // the same file recorded under another device number
	res := flow.Run(context.Background(), in,
		newEnv(m, &fakeSafety{verify: safety.Verdict{OK: true}}, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the file converted after the remount",
			res.Outcome, res.Reason, res.Message)
	}
}

func TestRunRequeuesAFileStillBeingWritten(t *testing.T) {
	root, src, _ := libraryFile(t, "clip.mkv", "h264")
	in := runInput(t, root, src)
	in.Size++ // the record is stale either way
	env := newEnv(&fake.Media{}, &fakeSafety{}, &recorder{}, starterFlow(t), nil)
	env.Sleep = func(time.Duration) {
		// The second look sees a file that is still moving.
		if err := os.WriteFile(src, []byte("growing"), 0o600); err != nil {
			t.Errorf("grow: %v", err)
		}
	}
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != "file.still_changing" {
		t.Fatalf("result = %+v, want requeue file.still_changing", res)
	}
}

func TestRunSourceTheProbeRefusesIsSkipped(t *testing.T) {
	root, src, _ := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{ProbeErrors: map[string]error{src: media.ErrNotMedia}}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, &fakeSafety{}, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSkip || res.Reason != "source.unreadable" {
		t.Fatalf("result = %+v, want skip source.unreadable", res)
	}
}

func TestRunKeepsTheOriginalWhenTheCheckSaysNo(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: false, Code: safety.CodeTooShort,
		Message: "The new file is shorter than the original.", NextAction: safety.NextKeepOriginal}}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != safety.CodeTooShort {
		t.Fatalf("result = %+v, want bigger_kept %s", res, safety.CodeTooShort)
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder %s still there", sf.staged[0].Folder)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("source is gone: %v", err)
	}
}

func TestRunMayPassWhenTheCheckCouldNotRun(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verifyE: errors.New("ffprobe timed out")}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeMayPass || res.Reason != "check.unavailable" {
		t.Fatalf("result = %+v, want may_pass check.unavailable", res)
	}
	if res.NextAction != flow.NextTriedAgain {
		t.Errorf("next action = %q, want %q", res.NextAction, flow.NextTriedAgain)
	}
}

func TestRunKeepsTheOriginalWhenTheResultIsNotSmaller(t *testing.T) {
	root, src, info := libraryFile(t, "tiny.mkv", "h264")
	// The staged "encoded" file is larger than this 1-byte source.
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := runInput(t, root, src)
	in.Size = 1
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), in, newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "size.not_smaller" {
		t.Fatalf("result = %+v, want bigger_kept size.not_smaller", res)
	}
	if sf.placedTo != "" {
		t.Errorf("placed %q although the result was not smaller", sf.placedTo)
	}
	// L-SAFE-7: the job log says both sizes, so the drawer can show why the original stayed.
	var size *events.Event
	for _, e := range bus.all() {
		if e.Kind == events.KindSize {
			e := e
			size = &e
		}
	}
	if size == nil {
		t.Fatal("no size event; the log must say how big the result was")
	}
	if size.SizeBefore != 1 || size.SizeAfter != 7 || !strings.Contains(size.Message, "1 B") || !strings.Contains(size.Message, "7 B") {
		t.Errorf("size event = %+v; want both sizes, 1 B and 7 B", *size)
	}
	// The run's end keeps its sentence here: the job's decision line says "N% bigger · original kept",
	// so the reason the size rule kept it is not said anywhere else.
	var runEnd *events.Event
	for _, e := range bus.all() {
		if e.Kind == events.KindRunEnd {
			e := e
			runEnd = &e
		}
	}
	if runEnd == nil || runEnd.Message != res.Message {
		t.Errorf("run end = %+v; want the size rule's sentence %q", runEnd, res.Message)
	}
}

func TestRunCancelMidEncodeIsCancelledAndCleansUp(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	ctx, cancel := context.WithCancel(context.Background())
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			cancel() // the stop lands while ffmpeg is running
			<-ctx.Done()
			return media.Result{ExitCode: -1}, ctx.Err()
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(ctx, runInput(t, root, src), newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeCancelled {
		t.Fatalf("result = %+v, want cancelled", res)
	}
	if len(sf.staged) != 1 {
		t.Fatalf("staged %d times, want 1", len(sf.staged))
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder %s still there after a cancel", sf.staged[0].Folder)
	}
}

func TestRunEncodeFailureIsFatalWithKeyLines(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{
		Probes: map[string]media.Info{src: info},
		Runs:   []fake.RunScript{{Result: media.Result{ExitCode: 1, KeyLines: []string{"x265 [error]: out of memory"}}, Err: errors.New("ffmpeg exited 1")}},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	var raw bytes.Buffer
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, bus, starterFlow(t), &raw))
	if res.Outcome != flow.OutcomeFatal || res.Reason != "encode.failed" || res.FailedStep != "video" {
		t.Fatalf("result = %+v, want fatal encode.failed in the video step", res)
	}
	if res.NextAction != flow.NextRetryLog {
		t.Errorf("next action = %q, want %q", res.NextAction, flow.NextRetryLog)
	}
	if len(res.KeyLines) != 1 || res.KeyLines[0] != "x265 [error]: out of memory" {
		t.Errorf("key lines = %v", res.KeyLines)
	}
	if !strings.Contains(raw.String(), "out of memory") {
		t.Errorf("raw file = %q, want ffmpeg's tail", raw.String())
	}
	// The failure's key line is in the log under the step that failed; without it the Video block
	// ends without a reason. The tool's own words are said once, by the run's own end line (#1005),
	// which is stamped with the failed step so the page shows it with that step; the card gets a
	// sentence instead (res.Message).
	var keyLines, failureSentences []events.Event
	for _, e := range bus.all() {
		if e.Kind != events.KindError || e.StepID != "video" {
			continue
		}
		if e.Message == res.Message {
			failureSentences = append(failureSentences, e)
		} else {
			keyLines = append(keyLines, e)
		}
	}
	if len(failureSentences) != 0 {
		t.Errorf("error lines repeating the sentence = %+v; want the run end to say it once", failureSentences)
	}
	if len(keyLines) != 1 || keyLines[0].Message != "x265 [error]: out of memory" ||
		keyLines[0].StepIndex != 1 || keyLines[0].StepName != "Video" {
		t.Errorf("video key lines = %+v; want ffmpeg's key line on step 1", keyLines)
	}
	var ends []events.Event
	for _, e := range bus.all() {
		if e.Kind == events.KindRunEnd {
			ends = append(ends, e)
		}
	}
	if len(ends) != 1 {
		t.Fatalf("run end events = %+v; want one", ends)
	}
	end := ends[0]
	if end.Message != "ffmpeg exited 1" || end.Level != events.LevelError ||
		end.StepIndex != 1 || end.StepID != "video" || end.StepName != "Video" {
		t.Errorf("run end = %+v; want the tool's own words once, under the failed step at error level", end)
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder still there after a failure")
	}
}

// TestRunWritesTheLogWhileAStepRuns: a long step's lines land in the log as they happen, not when
// ffmpeg exits. On a user's box jobs/1/1.log was 0 bytes six minutes into a CPU convert, and the
// Job log page had nothing to show while it worked.
func TestRunWritesTheLogWhileAStepRuns(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	var raw bytes.Buffer
	var atStepStart, afterProgress string
	bus := &recorder{}
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			atStepStart = raw.String()
			if p == nil {
				t.Error("the encode ran without a progress callback")
			} else {
				p(media.Progress{OutTime: 30 * time.Second, TotalSize: 128000000, Speed: 4.2})
			}
			afterProgress = raw.String()
			// A last block inside the note interval: the callback alone will not store it, so only
			// gpu.go's finishProgress keeps the run's final line in the history (field test #2 review F2).
			if p != nil {
				p(media.Progress{OutTime: 40 * time.Second, TotalSize: 128000000, Speed: 4.2})
			}
			return media.Result{}, nil
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), &raw))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v, want smaller", res)
	}
	// The step line was in the file before the step did its work.
	if !strings.Contains(atStepStart, "1. ") {
		t.Errorf("raw file while the step ran = %q, want its step line", atStepStart)
	}
	// And the progress line was written inside the run, not after it.
	if !strings.Contains(afterProgress, "Encoded 50% (0:00:30), 128.0 MB, 4.2x") {
		t.Errorf("raw file after one progress block = %q, want the progress line", afterProgress)
	}
	// The Job log page reads the stored events: the same line is one.
	found := false
	for _, e := range bus.all() {
		if e.Kind == events.KindNote && e.Message == "Encoded 50% (0:00:30), 128.0 MB, 4.2x" {
			found = true
		}
	}
	if !found {
		t.Errorf("no progress note in the job's log: %v", frameKinds(bus.all()))
	}
	// The final block arrived inside the interval, so it is stored only because the run finishes the
	// progress after Media.Run returns.
	final := false
	for _, e := range bus.all() {
		if e.Kind == events.KindNote && e.Message == "Encoded 67% (0:00:40), 128.0 MB, 4.2x" {
			final = true
		}
	}
	if !final {
		t.Errorf("the final progress note is missing: %v", frameKinds(bus.all()))
	}
}

// TestRunStampsEachLineWithItsStep: the job log puts a line under the step it happened in — the
// encode's command under Video, the size and placing under Save — while the run's own start and end
// lines stay the job's. All three steps are decided during planning, so without the stamp every one
// of these lines lands under the last step.
func TestRunStampsEachLineWithItsStep(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v, want smaller", res)
	}
	firstOf := func(k events.Kind) (events.Event, bool) {
		for _, e := range bus.all() {
			if e.Kind == k {
				return e, true
			}
		}
		return events.Event{}, false
	}
	if e, ok := firstOf(events.KindCommand); !ok || e.StepID != "video" || e.StepName != "Video" || e.StepIndex != 1 {
		t.Errorf("command line = %+v; want it stamped Video (1)", e)
	}
	if e, ok := firstOf(events.KindSize); !ok || e.StepID != "save" || e.StepName != "Save" || e.StepIndex != 3 {
		t.Errorf("size line = %+v; want it stamped Save (3)", e)
	}
	if e, ok := firstOf(events.KindRunEnd); !ok || e.StepIndex != 0 {
		t.Errorf("run end = %+v; want the job's own line, not a step's", e)
	}
}

// TestRunKeepsTheStagingFolderWhenTheSourceIsLeftBehind is the link fallback: the output is at its
// final name, but the staged copy could not be removed. The run is a success with a warning, and the
// folder is kept for the sweep rather than deleted under the caller.
func TestRunKeepsTheStagingFolderWhenTheSourceIsLeftBehind(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	final := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}, placeLeftBehind: true}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller || res.Reason != "source.not_removed" || res.OutputPath != final {
		t.Fatalf("result = %+v, want smaller source.not_removed at %s", res, final)
	}
	if _, err := os.Stat(final); err != nil {
		t.Errorf("the output is not at its final name: %v", err)
	}
	if len(sf.staged) != 1 {
		t.Fatalf("staged %d times, want 1", len(sf.staged))
	}
	if _, err := os.Stat(sf.staged[0].Folder); err != nil {
		t.Errorf("staging folder removed although the staged copy was left behind: %v", err)
	}
	if _, err := os.Stat(sf.staged[0].Path); err != nil {
		t.Errorf("staged copy removed: %v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the original is gone: %v", err)
	}
}

func TestRunPlaceFailureIsFatalAndCleansUp(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}, placeE: errors.New("permission denied")}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeFatal || res.Reason != "save.failed" || res.FailedStep != "save" {
		t.Fatalf("result = %+v, want fatal save.failed", res)
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder still there after a failed place")
	}
}

func TestRunSkipWhenTheEncoderRefuses(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	info.Video[0].HDR = media.HDR{DolbyVision: true, DVProfile: 5}
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	res := flow.Run(context.Background(), runInput(t, root, src),
		newEnv(m, &fakeSafety{}, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSkip || res.Reason != "encode.skip" {
		t.Fatalf("result = %+v, want skip encode.skip for a DV profile 5 source", res)
	}
}

// TestPlanFileIsTheSameAnswerAsTheRun pins PlanFile's shape: the starter on an H.264 file plans
// HEVC at quality 3's CRF, and an HEVC file has nothing to do.
func TestPlanFileIsTheSameAnswerAsTheRun(t *testing.T) {
	rev := flow.Revision{WorkflowID: 7, Rev: 1, Flow: starterFlow(t)}
	info := media.Info{
		Path:   "/library/clip.mkv",
		Format: media.Format{Names: []string{"matroska", "webm"}},
		Video:  []media.VideoTrack{{Index: 0, Codec: "h264", Width: 1920, Height: 1080}},
	}
	d, plan, err := flow.PlanFile(rev, info, flow.Env{})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work() {
		t.Errorf("decisions = %+v, want work", d.Steps)
	}
	if plan.Video.Codec != encode.CodecHEVC || plan.Video.CRF == nil || *plan.Video.CRF != 23 {
		t.Errorf("plan = %+v, want HEVC CRF 23", plan.Video)
	}
	if plan.Container != encode.ContainerMKV || filepath.ToSlash(plan.Output) != "/library/clip-shrunk.mkv" {
		t.Errorf("save = %q %q", plan.Container, plan.Output)
	}

	info.Video[0].Codec = "hevc"
	d, _, err = flow.PlanFile(rev, info, flow.Env{})
	if err != nil {
		t.Fatalf("plan hevc: %v", err)
	}
	if d.Work() {
		t.Errorf("an HEVC file planned work: %+v", d.Steps)
	}
	if d.Reasons()[0] != "video.already_target" || d.Reasons()[1] != "audio.no_audio" || d.Reasons()[2] != "save.nothing" {
		t.Errorf("reasons = %v", d.Reasons())
	}
}

// TestFlowJSONRoundTrips keeps the saved revision shape stable: a starter's flow survives the
// JSON the store writes.
func TestFlowJSONRoundTrips(t *testing.T) {
	f := starterFlow(t)
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back flow.Flow
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.Steps) != 3 || back.Steps[0].ID != "video" {
		t.Errorf("flow = %+v", back)
	}
	var settings map[string]any
	if err := json.Unmarshal(back.Steps[0].Settings, &settings); err != nil || settings["format"] != "hevc" {
		t.Errorf("settings = %v (%v)", settings, err)
	}
}

// An already-target video (HEVC) with an audio change: the run copies the video (-c:v copy), looks up no encoder, names no
// empty encoder, and the job ends done.
func TestRunAlreadyTargetVideoWithAnAudioChangeCopiesTheVideo(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "hevc")
	// Real bit rates, so the audio is converted rather than kept as a small lossy track.
	for i := range info.Audio {
		info.Audio[i].BitRate = 640_000
	}
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	env := newEnv(m, sf, bus, setAudio(t, starterFlow(t), "opus"), nil)
	res := flow.Run(context.Background(), runInput(t, root, src), env)
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v, want the job done (smaller)", res)
	}
	copied := false
	for _, argv := range m.Argvs() {
		for i := 0; i+1 < len(argv); i++ {
			if argv[i] == "-c:v:0" && argv[i+1] == "copy" {
				copied = true
			}
		}
	}
	if !copied {
		t.Errorf("the encode command does not copy the video: %v", m.Argvs())
	}
	for _, ev := range bus.all() {
		if strings.Contains(ev.Message, "no processor encoder") || ev.Message == "" && ev.Kind == events.KindNote {
			t.Errorf("a bad encoder line: %+v", ev)
		}
	}
}

// setAudio sets the audio step's format, so the run converts the audio (the source is E-AC-3 and the test asks for Opus).
func setAudio(t *testing.T, f flow.Flow, audio string) flow.Flow {
	t.Helper()
	for i, ref := range f.Steps {
		if ref.Type != "audio.tracks" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		s["format"] = audio
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		f.Steps[i].Settings = b
	}
	return f
}

// A video encode failure ends the video step failed with the step's own line; the save step, which did
// not run, has no end. The reason is the run's end line alone, not a second copy here.
func TestRunVideoEncodeFailureEndsVideoFailedAndNotSave(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{
		Probes: map[string]media.Info{src: info},
		Runs:   []fake.RunScript{{Result: media.Result{ExitCode: 1, KeyLines: []string{"x265 [error]: out of memory"}}, Err: errors.New("ffmpeg exited 1")}},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeFatal || res.FailedStep != "video" {
		t.Fatalf("result = %+v, want fatal in the video step", res)
	}
	var videoEnd *events.Event
	var videoLabel string
	saveEnded := false
	for i, ev := range bus.all() {
		if ev.Kind == events.KindDecision && ev.StepID == "video" {
			videoLabel = ev.Message
		}
		if ev.Kind == events.KindStepEnd && ev.StepID == "video" {
			videoEnd = &bus.all()[i]
		}
		if ev.Kind == events.KindStepEnd && ev.StepID == "save" {
			saveEnded = true
		}
	}
	if videoEnd == nil || videoEnd.Level != events.LevelError || videoLabel == "" || videoEnd.Message != videoLabel {
		t.Errorf("video step end = %+v, want it failed with the step's own line %q", videoEnd, videoLabel)
	}
	if saveEnded {
		t.Errorf("the save step has an end, but it did not run")
	}
}

// A share that drops after the encode requeues the job: the video and audio steps are done, the save step stays unended, and no
// step is ended failed.
func TestRunShareDroppingAfterTheEncodeLeavesSaveUnended(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info, filepath.Join(root, "clip-shrunk.mkv"): info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	env := newEnv(m, sf, bus, starterFlow(t), nil)
	calls := 0
	env.ShareDown = func(ctx context.Context, point string) bool {
		calls++
		return calls > 1 // up at the start, down after the encode
	}
	in := runInput(t, root, src)
	in.OnShare = true
	in.SharePoint = root
	in.LibraryRoot = root
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue {
		t.Fatalf("result = %+v, want requeue (the share dropped)", res)
	}
	if calls != 2 {
		t.Fatalf("the share was checked %d times; the drop must come after the encode, so twice", calls)
	}
	ended := map[string]events.Level{}
	for _, ev := range bus.all() {
		if ev.Kind == events.KindStepEnd {
			ended[ev.StepID] = ev.Level
		}
	}
	if _, ok := ended["save"]; ok {
		t.Errorf("the save step was ended; a requeue leaves it unended")
	}
	for _, id := range []string{"video", "audio"} {
		if lv, ok := ended[id]; !ok || lv != events.LevelInfo {
			t.Errorf("step %s ends %v (ended %v), want done before the requeue", id, lv, ok)
		}
	}
}

// A cancel during the encode ends no step done: the encode did not finish, so the video and audio steps are not done.
func TestRunCancelDuringEncodeEndsNoStepDone(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	ctx, cancel := context.WithCancel(context.Background())
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			cancel()
			<-ctx.Done()
			return media.Result{ExitCode: -1}, ctx.Err()
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(ctx, runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeCancelled {
		t.Fatalf("result = %+v, want cancelled", res)
	}
	for _, ev := range bus.all() {
		if ev.Kind == events.KindStepEnd && (ev.StepID == "video" || ev.StepID == "audio" || ev.StepID == "save") {
			t.Errorf("step %s ended (level %s) on a cancel during the encode; none may end done", ev.StepID, ev.Level)
		}
	}
}

// The new file is private while it is staged, but in place it must be as readable as the original was, or a media
// server running as another user loses a file it could read (fresh-CT check 12-16: outputs were 0600).
func TestRunGivesTheNewFileTheOriginalsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has a read-only flag, not permission bits")
	}
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	if err := os.Chmod(src, 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if sf.placedMode != 0o644 {
		t.Errorf("placed file mode = %o, want the original's 644", sf.placedMode)
	}
}

// otherGroup is one of the test user's groups that is not its own group, so a file can be given it; the test skips
// where there is none.
func otherGroup(t *testing.T) int {
	t.Helper()
	gs, err := os.Getgroups()
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no Unix groups here")
	}
	for _, g := range gs {
		if g != os.Getegid() {
			return g
		}
	}
	t.Skip("the test user is in no other group")
	return 0
}

// A library a media server reads through its group (640 media:media) stays readable to it: the new file gets the
// original's group as well as its permission bits (manager 12-16: in v0.2.1, the same bug as the mode).
func TestRunGivesTheNewFileTheOriginalsGroup(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	group := otherGroup(t)
	if err := os.Chown(src, -1, group); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o640); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if sf.placedMode != 0o640 || sf.placedGID != group {
		t.Errorf("placed file = mode %o group %d, want the original's 640 and group %d", sf.placedMode, sf.placedGID, group)
	}
	if w := said(bus, events.KindWarning); len(w) != 0 {
		t.Errorf("warnings = %q, want none", w)
	}
}

// A group the system will not give keeps the good result, with one line that names the group and the fix.
func TestRunKeepsTheFileAndSaysSoWhenTheGroupIsRefused(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	group := otherGroup(t)
	if err := os.Chown(src, -1, group); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o640); err != nil {
		t.Fatal(err)
	}
	defer flow.RefuseChownForTest()()
	want := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	bus := &recorder{}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if sf.placedMode != 0o640 {
		t.Errorf("placed file mode = %o, want the original's 640 even without the group", sf.placedMode)
	}
	name := strconv.Itoa(group)
	if g, err := user.LookupGroupId(name); err == nil {
		name = g.Name
	}
	w := said(bus, events.KindWarning)
	if len(w) != 1 || !strings.Contains(w[0], "("+name+")") || !strings.Contains(w[0], "Add the syp user to the "+name+" group.") {
		t.Errorf("warnings = %q, want one line naming group %s and the fix", w, name)
	}
}
