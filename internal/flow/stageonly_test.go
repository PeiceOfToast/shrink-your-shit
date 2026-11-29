// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// A paired machine runs the same engine, but stops after the result check: the file it made is left in its staging
// folder with the identity the server checks, and nothing on that machine places or renames an original (L-REM-3).
// The server commits what the run left; these tests are that pair end to end, with the fake safety standing in for
// each side's file boundary.

// copyFlow is the starter saving the new file beside the original, so the commit places rather than swaps.
func copyFlow(t *testing.T) flow.Flow {
	t.Helper()
	f := starterFlow(t)
	for i, ref := range f.Steps {
		if ref.Type != "file.save" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		s["where"] = "next_to_original"
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		f.Steps[i].Settings = b
	}
	return f
}

// stageOnly runs one stage-only run of the starter on a fresh library file and hands back its staging report.
func stageOnly(t *testing.T) (root, src string, info media.Info, in flow.RunInput, res flow.Result, worker *fakeSafety) {
	t.Helper()
	root, src, info = libraryFile(t, "clip.mkv", "h264")
	worker = &fakeSafety{verify: safety.Verdict{OK: true}}
	in = runInput(t, root, src)
	in.StageOnly = true
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	res = flow.Run(context.Background(), in, newEnv(m, worker, &recorder{}, starterFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller || res.Staged == nil {
		t.Fatalf("stage-only run = %q (%s: %s) staged %v, want smaller with a staged file",
			res.Outcome, res.Reason, res.Message, res.Staged)
	}
	return root, src, info, in, res, worker
}

// TestStageOnlyRunLeavesItsStagedFile: the run stops after the check, keeps the staging folder, and reports the
// file with its identity and both sizes; the original is untouched because this run places nothing.
func TestStageOnlyRunLeavesItsStagedFile(t *testing.T) {
	root, src, _, in, res, worker := stageOnly(t)

	if worker.placedTo != "" {
		t.Fatalf("a stage-only run placed %q; only the server commits", worker.placedTo)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("the original is gone after a stage-only run: %v", err)
	}
	st := res.Staged
	staged, err := os.Stat(st.Path)
	if err != nil {
		t.Fatalf("the staged file is gone: %v", err)
	}
	if !strings.HasSuffix(st.Folder, ".syp-tmp") || !strings.HasPrefix(st.Folder, root) {
		t.Errorf("staged folder = %q; want a staging folder in the library", st.Folder)
	}
	if st.SizeBefore != in.Size || st.SizeAfter != staged.Size() {
		t.Errorf("sizes = %d -> %d; want %d -> %d", st.SizeBefore, st.SizeAfter, in.Size, staged.Size())
	}
	if st.Ident.Size != staged.Size() || st.Ident.Hash == "" || st.Ident.MTime != staged.ModTime().UnixNano() {
		t.Errorf("identity = %+v; want the staged file's own size, mtime and hash", st.Ident)
	}
	if res.OutputPath != "" {
		t.Errorf("output path = %q; a stage-only run has placed nothing", res.OutputPath)
	}
	if want := "clip-shrunk.mkv"; filepath.Base(st.Name) != want {
		t.Errorf("the new file's name = %q, want %q", st.Name, want)
	}
}

// TestCommitPlacesWhatTheWorkerStaged: the server commits the reported file through its own Safety, so the place
// happens on the server and the original is still there afterwards. The worker's file boundary is never used on
// the server side.
func TestCommitPlacesWhatTheWorkerStaged(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	stagedFolder, err := os.MkdirTemp(root, ".out.*.syp-tmp")
	if err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(stagedFolder, "out.mkv")
	if err := os.WriteFile(stagedPath, []byte("encoded"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := safety.Identify(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(src)
	want := filepath.Join(root, "clip-shrunk.mkv")
	server := &fakeSafety{}
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	env := newEnv(m, server, &recorder{}, copyFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip-shrunk.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("commit = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if server.placedTo != want {
		t.Fatalf("the server placed %q, want %q", server.placedTo, want)
	}
	if res.OutputPath != want {
		t.Errorf("output = %q, want %q", res.OutputPath, want)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the original moved when the commit placed a copy: %v", err)
	}
	if _, err := os.Stat(stagedFolder); !os.IsNotExist(err) {
		t.Errorf("the staging folder is still there after the place")
	}
}

// TestCommitSwapsWhatTheWorkerStaged: a replace flow's swap is the server's journal doing it, on the server's paths.
// The staged file goes in, the original goes to the trash, and the run's message says so.
func TestCommitSwapsWhatTheWorkerStaged(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	stagedFolder, err := os.MkdirTemp(root, ".out.*.syp-tmp")
	if err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(stagedFolder, "out.mkv")
	if err := os.WriteFile(stagedPath, []byte("encoded"), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := safety.Identify(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(src)
	want := filepath.Join(root, "clip.mkv")
	rp := &fakeReplacer{}
	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	env := newEnv(m, &fakeSafety{}, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)

	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("commit = %q (%s: %s), want smaller", res.Outcome, res.Reason, res.Message)
	}
	if !rp.called {
		t.Fatal("the server's journal never swapped; a replace must go through it")
	}
	if rp.got.Original != src || rp.got.Staged != stagedPath || rp.got.Final != want {
		t.Errorf("swap plan = %+v; want the original %q, the staged file %q and the final %q",
			rp.got, src, stagedPath, want)
	}
	if !strings.HasPrefix(res.Message, "Replaced ") {
		t.Errorf("message = %q, want the replace's own sentence", res.Message)
	}
}

// TestCommitRefusesAStagedFileThatChanged: a file that changed between the machine's identity and the server's read
// is refused as done/bigger_kept, and the original is not touched.
func TestCommitRefusesAStagedFileThatChanged(t *testing.T) {
	_, src, info, in, run, _ := stageOnly(t)
	st := *run.Staged
	f, err := os.OpenFile(st.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("more"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	server := &fakeSafety{}
	rp := &fakeReplacer{}
	env := newEnv(&fake.Media{Probes: map[string]media.Info{src: info}}, server, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	res := flow.Commit(context.Background(), flow.CommitInput{RunInput: in, Staged: st}, env)

	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "staged.changed" {
		t.Fatalf("commit = %q (%s), want bigger_kept/staged.changed", res.Outcome, res.Reason)
	}
	if server.placedTo != "" || rp.called {
		t.Errorf("a changed staged file was placed (place %q, swap %v)", server.placedTo, rp.called)
	}
	if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, bytes.Repeat([]byte("source"), 100)) {
		t.Errorf("the original changed: %v", err)
	}
	if _, err := os.Stat(st.Folder); !os.IsNotExist(err) {
		t.Errorf("the staging folder of a refused file is still there")
	}
}

// TestCommitAppliesTheSizeRule: the server measures the staged file itself; one that is not smaller is refused as
// done/bigger_kept even though the worker's own check passed it.
func TestCommitAppliesTheSizeRule(t *testing.T) {
	root, src, _ := libraryFile(t, "clip.mkv", "h264")
	stagedFolder, err := os.MkdirTemp(root, ".out.*.syp-tmp")
	if err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(stagedFolder, "out.mkv")
	if err := os.WriteFile(stagedPath, bytes.Repeat([]byte("x"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	ident, err := safety.Identify(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(src) // 600 bytes: the staged file is bigger
	server := &fakeSafety{}
	env := newEnv(&fake.Media{}, server, &recorder{}, copyFlow(t), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip-shrunk.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)

	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "size.not_smaller" {
		t.Fatalf("commit = %q (%s), want bigger_kept/size.not_smaller", res.Outcome, res.Reason)
	}
	if res.SizeAfter != 1000 {
		t.Errorf("size after = %d; want the server's own measurement, 1000", res.SizeAfter)
	}
	if server.placedTo != "" {
		t.Errorf("a file the server measured as bigger was placed at %q", server.placedTo)
	}
}
