// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// Replace mode: a result that is not smaller than the original is refused, and the original file is left exactly as it
// was. The run path measures the staged result and keeps the original (run.go); the commit path re-measures the uploaded
// file and does the same (commit.go).
func TestRunReplaceKeepsTheOriginalWhenTheResultIsBigger(t *testing.T) {
	root, src, info := libraryFile(t, "tiny.mkv", "h264")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := runInput(t, root, src)
	in.Size = 1 // the encoded result is larger than this one-byte original
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(context.Background(), in, newEnv(m, sf, &recorder{}, setReplace(t, starterFlow(t)), nil))
	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "size.not_smaller" {
		t.Fatalf("result = %+v; want bigger_kept size.not_smaller", res)
	}
	if sf.placedTo != "" {
		t.Errorf("placed %q although the result was bigger; replace must not swap it in", sf.placedTo)
	}
	if body, err := os.ReadFile(src); err != nil || string(body) != "x" {
		t.Errorf("original = %q (%v); want it untouched", body, err)
	}
}

func TestCommitReplaceKeepsTheOriginalWhenTheStagedFileIsBigger(t *testing.T) {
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
	env := newEnv(&fake.Media{}, server, &recorder{}, setReplace(t, copyFlow(t)), nil)
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip-shrunk.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)
	if res.Outcome != flow.OutcomeBiggerKept || res.Reason != "size.not_smaller" {
		t.Fatalf("commit = %q (%s); want bigger_kept size.not_smaller", res.Outcome, res.Reason)
	}
	if server.placedTo != "" {
		t.Errorf("placed %q although the staged file was bigger; replace must not swap it in", server.placedTo)
	}
}

// setWhenBigger makes the save step replace even a bigger result (whenBigger = replace), with where = replace.
func setWhenBigger(t *testing.T, f flow.Flow) flow.Flow {
	t.Helper()
	f = setReplace(t, f)
	for i, ref := range f.Steps {
		if ref.Type != "file.save" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		s["whenBigger"] = "replace"
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		f.Steps[i].Settings = b
	}
	return f
}

// Replace anyway: the same bigger result that is kept above is replaced, and its outcome says so.
func TestRunReplaceAnywayReplacesABiggerResult(t *testing.T) {
	root, src, info := libraryFile(t, "tiny.mkv", "h264")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := runInput(t, root, src)
	in.Size = 1 // the encoded result is larger than this one-byte original
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	env := newEnv(m, sf, &recorder{}, setWhenBigger(t, starterFlow(t)), nil)
	rp := &fakeReplacer{}
	env.Replacer = rp
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeBiggerReplaced {
		t.Fatalf("result = %+v; want bigger_replaced", res)
	}
	if !rp.called {
		t.Errorf("the swap was not asked for; replace anyway must swap the bigger result in")
	}
}

func TestCommitReplaceAnywayReplacesABiggerStagedFile(t *testing.T) {
	root, src, _ := libraryFile(t, "clip.mkv", "h264")
	if err := os.Chmod(src, 0o644); err != nil {
		t.Fatal(err)
	}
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
	env := newEnv(&fake.Media{}, server, &recorder{}, setWhenBigger(t, copyFlow(t)), nil)
	rp := &fakeReplacer{}
	env.Replacer = rp
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip-shrunk.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)
	if res.Outcome != flow.OutcomeBiggerReplaced {
		t.Fatalf("commit = %q (%s); want bigger_replaced", res.Outcome, res.Reason)
	}
	if !rp.called {
		t.Errorf("the swap was not asked for; replace anyway must swap the staged file in")
	}
	if runtime.GOOS != "windows" && rp.stagedMode != 0o644 { // Windows has a read-only flag, not modes
		t.Errorf("the committed file's mode = %o, want the original's 644", rp.stagedMode)
	}
}

// Replace anyway does not skip the output checks: a result the checks refuse is left alone, bigger or not, and nothing
// is swapped in.
func TestRunReplaceAnywayStillRefusesAFailedOutputCheck(t *testing.T) {
	root, src, info := libraryFile(t, "tiny.mkv", "h264")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := runInput(t, root, src)
	in.Size = 1
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: false, Code: "check.too_short", Message: "too short"}}
	env := newEnv(m, sf, &recorder{}, setWhenBigger(t, starterFlow(t)), nil)
	rp := &fakeReplacer{}
	env.Replacer = rp
	res := flow.Run(context.Background(), in, env)
	if res.Outcome == flow.OutcomeBiggerReplaced {
		t.Fatalf("result = %+v; a refused check must not be replaced", res)
	}
	if rp.called {
		t.Errorf("the swap was asked for although the output check refused")
	}
}

// Replace anyway on the mounted commit: a staged file that changed after the worker made it is still refused, bigger
// or not, and nothing is swapped in.
func TestCommitReplaceAnywayStillRefusesAChangedStagedFile(t *testing.T) {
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
	// The file changes after the worker made it: its size no longer matches the identity it reported.
	if err := os.WriteFile(stagedPath, bytes.Repeat([]byte("y"), 1200), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(src)
	server := &fakeSafety{}
	env := newEnv(&fake.Media{}, server, &recorder{}, setWhenBigger(t, copyFlow(t)), nil)
	rp := &fakeReplacer{}
	env.Replacer = rp
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged: flow.StagedRun{
			Folder: stagedFolder, Path: stagedPath, Name: "clip-shrunk.mkv", Ident: ident,
			SizeBefore: st.Size(), SizeAfter: ident.Size,
		},
	}, env)
	if res.Outcome == flow.OutcomeBiggerReplaced || rp.called {
		t.Fatalf("commit = %q (%s), swap asked = %v; a changed staged file must be refused", res.Outcome, res.Reason, rp.called)
	}
}

// Replace anyway on the NoMount upload: an upload the output check refuses is left alone, bigger or not.
func TestCommitNoMountReplaceAnywayStillRefusesAFailedCheck(t *testing.T) {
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
	server := &fakeSafety{verify: safety.Verdict{OK: false, Code: "check.too_short", Message: "too short"}}
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	env := newEnv(m, server, &recorder{}, setWhenBigger(t, copyFlow(t)), nil)
	rp := &fakeReplacer{}
	env.Replacer = rp
	res := flow.Commit(context.Background(), flow.CommitInput{
		RunInput: runInput(t, root, src),
		Staged:   flow.StagedRun{Folder: folder, Path: stagedPath, Name: "clip-shrunk.mkv"},
		NoMount:  true,
	}, env)
	if res.Outcome == flow.OutcomeBiggerReplaced || rp.called {
		t.Fatalf("commit = %q (%s), swap asked = %v; a refused check must not be replaced", res.Outcome, res.Reason, rp.called)
	}
}
