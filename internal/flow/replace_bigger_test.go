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
