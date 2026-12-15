// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// A no-mount job's result arrives as an upload, not as a file on a folder both machines see (proposal §3, "No
// mount"). Nothing on this disk can confirm the machine's identity of it, so the server re-runs the run's result
// check against its own probe and plan before it places anything.

// uploadedSetup is one no-mount job's upload folder: the bytes the machine sent, waiting for the commit.
func uploadedSetup(t *testing.T, content []byte) (root, src string, info media.Info, folder, stagedPath string) {
	t.Helper()
	root, src, info = libraryFile(t, "clip.mkv", "h264")
	var err error
	folder, err = os.MkdirTemp(root, ".clip.job7.0123456789abcdef01234567.syp-tmp")
	if err != nil {
		t.Fatal(err)
	}
	stagedPath = filepath.Join(folder, "out.mkv")
	if err := os.WriteFile(stagedPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return root, src, info, folder, stagedPath
}

// TestCommitRechecksAnUploadedFile: the commit probes the original from its own disk, plans the stored revision, and
// runs the result check on the uploaded file before placing it. The check reads the upload and the original's probe.
func TestCommitRechecksAnUploadedFile(t *testing.T) {
	root, src, info, folder, stagedPath := uploadedSetup(t, bytes.Repeat([]byte("x"), 300))
	want := filepath.Join(root, "clip-shrunk.mkv")
	server := &fakeSafety{verify: safety.Verdict{OK: true}}
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info, stagedPath: info}}
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("commit = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if server.verifyCalls != 1 || server.gotVerify.Path != stagedPath || server.gotVerifyAt.Path != src {
		t.Errorf("the check ran %d times on %q against %q; want once on the uploaded file and the original",
			server.verifyCalls, server.gotVerify.Path, server.gotVerifyAt.Path)
	}
	if server.gotWant.Video.Compare && (server.gotWant.Video.Width != 1920 || server.gotWant.Video.Height != 1080) {
		t.Errorf("the check's want = %+v; want the plan's picture", server.gotWant.Video)
	}
	if server.placedTo != want {
		t.Errorf("the server placed %q, want %q", server.placedTo, want)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the original moved: %v", err)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the upload folder is still there after the place")
	}
}

// TestCommitKeepsTheOriginalWhenTheUploadFailsTheCheck: the check's no is the server's own, so the upload never
// reaches the library and the original stays.
func TestCommitKeepsTheOriginalWhenTheUploadFailsTheCheck(t *testing.T) {
	root, src, info, folder, stagedPath := uploadedSetup(t, bytes.Repeat([]byte("x"), 300))
	server := &fakeSafety{verify: safety.Verdict{
		Code: "streams.missing", Message: "The new file is missing a stream the flow keeps."}}
	m := &fake.Media{Probes: map[string]media.Info{src: info, stagedPath: info}}
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)

	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "streams.missing" {
		t.Fatalf("commit = %q (%s), want bigger_kept/streams.missing", res.Outcome, res.Reason)
	}
	if server.verifyCalls != 1 {
		t.Errorf("the check ran %d times; want the server's own check before anything is placed", server.verifyCalls)
	}
	if server.placedTo != "" {
		t.Errorf("the server placed the upload at %q; a failed check keeps the original", server.placedTo)
	}
	if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, bytes.Repeat([]byte("source"), 100)) {
		t.Errorf("the original changed: %v", err)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the upload folder of a refused file is still there")
	}
}

// A no-mount upload that is not smaller than the original is refused by the server's own size rule, after the check
// passes: the original stays, and nothing is placed.
func TestCommitNoMountKeepsTheOriginalWhenTheUploadIsBigger(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := os.MkdirTemp(root, ".clip.job8.0123456789abcdef01234567.syp-tmp")
	if err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(folder, "out.mkv")
	if err := os.WriteFile(stagedPath, bytes.Repeat([]byte("x"), int(st.Size())+400), 0o600); err != nil {
		t.Fatal(err)
	}
	server := &fakeSafety{verify: safety.Verdict{OK: true}}
	m := &fake.Media{Probes: map[string]media.Info{src: info, stagedPath: info}}
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)

	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "size.not_smaller" {
		t.Fatalf("commit = %q (%s); want bigger_kept size.not_smaller", res.Outcome, res.Reason)
	}
	if server.placedTo != "" {
		t.Errorf("placed %q although the upload was bigger", server.placedTo)
	}
	if after, err := os.Stat(src); err != nil || after.Size() != st.Size() {
		t.Errorf("original = %v (%v); want it untouched at %d bytes", after, err, st.Size())
	}
}

// TestCommitNoMountJudgesTheUploadAtItsEncodersFloor: the server's re-check has no encoder of its own, so it reads the
// encoder from the uploaded file's ENCODER tag and judges the picture at that encoder's floor (K4).
func TestCommitNoMountJudgesTheUploadAtItsEncodersFloor(t *testing.T) {
	root, src, info, folder, stagedPath := uploadedSetup(t, bytes.Repeat([]byte("x"), 300))
	want := filepath.Join(root, "clip-shrunk.mkv")
	uploaded := info
	uploaded.Video = append([]media.VideoTrack(nil), info.Video...)
	uploaded.Video[0].Encoder = "Lavc60.3.100 HEVC_QSV"
	server := &fakeSafety{verify: safety.Verdict{OK: true}}
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info, stagedPath: uploaded}}
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("commit = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if got := server.gotWant.Video.Encoder; got != "hevc_qsv" {
		t.Errorf("the re-check got encoder %q, want hevc_qsv from the upload's ENCODER tag", got)
	}
}

// TestCommitNoMountRefusesANotMediaUploadAsBefore: an upload that is not media cannot be probed for its encoder. The
// lookup is best effort, so the check still reaches Verify, and Verify's own refusal stands (not a retry) (#1101 r2).
func TestCommitNoMountRefusesANotMediaUploadAsBefore(t *testing.T) {
	root, src, info, folder, stagedPath := uploadedSetup(t, bytes.Repeat([]byte("x"), 300))
	want := filepath.Join(root, "clip-shrunk.mkv")
	server := &fakeSafety{verify: safety.Verdict{OK: false, Code: safety.CodePicture,
		Message: "The new file's picture could not be read.", NextAction: safety.NextKeepOriginal}}
	m := &fake.Media{
		Probes:      map[string]media.Info{src: info, want: info},
		ProbeErrors: map[string]error{stagedPath: media.ErrNotMedia},
	}
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)
	if server.verifyCalls != 1 {
		t.Fatalf("the check ran %d times, want once: a not-media upload must reach Verify", server.verifyCalls)
	}
	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != safety.CodePicture {
		t.Errorf("commit = %q (%s), want bigger_kept with Verify's %s", res.Outcome, res.Reason, safety.CodePicture)
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("the refused upload was placed at %q", want)
	}
}

// TestCommitNoMountProbeTimeoutDoesNotCancelTheRun: the encoder lookup's own timeout (DeadlineExceeded) is a probe that
// failed, not a run that was cancelled. The run's context is alive, so the check still runs, and the result is Verify's (#1101 r3).
func TestCommitNoMountProbeTimeoutDoesNotCancelTheRun(t *testing.T) {
	root, src, info, folder, stagedPath := uploadedSetup(t, bytes.Repeat([]byte("x"), 300))
	want := filepath.Join(root, "clip-shrunk.mkv")
	server := &fakeSafety{verify: safety.Verdict{OK: true}}
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	// The lookup's child context really expires: a zero timeout is already past its deadline when the probe reads it,
	// so the probe fails with the context's own DeadlineExceeded. Nothing is injected.
	old := flow.SetUploadedEncoderProbeTimeoutForTest(0)
	t.Cleanup(func() { flow.SetUploadedEncoderProbeTimeoutForTest(old) })
	env := newEnv(m, server, &recorder{}, starterFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)
	if res.Outcome == flow.OutcomeCancelled {
		t.Fatalf("a probe timeout cancelled the run (%s); the run was alive", res.Message)
	}
	if server.verifyCalls != 1 {
		t.Fatalf("the check ran %d times, want once: a probe timeout must not stop the run before Verify", server.verifyCalls)
	}
	if res.Outcome != flow.OutcomeSmaller {
		t.Errorf("commit = %q (%s), want smaller: the result is Verify's", res.Outcome, res.Reason)
	}
}
