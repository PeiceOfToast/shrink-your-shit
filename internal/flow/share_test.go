// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// sum is the original's content, so a test can prove a run did not touch it.
func sum(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(b)
}

// TestRunShareDownChangesNothing: a share library is asked before the run reads anything; a share
// that is down puts the file back on the queue and nothing else happens — nothing is probed or
// staged, and the original is the same bytes (S3-7, risk 1). The requeue is never a try.
func TestRunShareDownChangesNothing(t *testing.T) {
	root, src, _ := libraryFile(t, "clip.mkv", "h264")
	before := sum(t, src)
	in := runInput(t, root, src)
	in.OnShare, in.SharePoint = true, root
	sf := &fakeSafety{}
	rp := &fakeReplacer{}
	env := newEnv(&fake.Media{}, sf, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	env.ShareDown = func(context.Context, string) bool { return true }

	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != flow.ReasonShareDropped {
		t.Fatalf("result = %+v, want requeue %s", res, flow.ReasonShareDropped)
	}
	if len(sf.staged) != 0 {
		t.Errorf("the run staged %d files; a share that is down is asked before anything is read", len(sf.staged))
	}
	if rp.called {
		t.Error("the original was swapped")
	}
	if got := sum(t, src); got != before {
		t.Error("the original changed; a run that stops for a dropped share must touch nothing")
	}
}

// TestShareFolderSwappedForALinkChangesNothing: the share's server can swap the library's own folder
// for a link out of the mount after the library was added. The run asks the same folder rule before
// it reads anything, so the link is refused like a share that cannot answer: nothing is read or
// written outside the mount and the job waits (risk 1).
func TestShareFolderSwappedForALinkChangesNothing(t *testing.T) {
	point := t.TempDir()
	outside := t.TempDir()
	outsideSrc := filepath.Join(outside, "clip.mkv")
	if err := os.WriteFile(outsideSrc, bytes.Repeat([]byte("outside"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(point, "Films")
	if err := os.Symlink(outside, root); err != nil {
		t.Skipf("this host will not make a link: %v", err)
	}
	before := sum(t, outsideSrc)

	sf := &fakeSafety{}
	rp := &fakeReplacer{}
	env := newEnv(&fake.Media{}, sf, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	env.ShareDown = func(context.Context, string) bool { return false } // the share itself answers

	in := runInput(t, root, filepath.Join(root, "clip.mkv"))
	in.OnShare, in.SharePoint = true, point
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != flow.ReasonShareDropped {
		t.Fatalf("result = %+v, want requeue %s", res, flow.ReasonShareDropped)
	}
	if len(sf.staged) != 0 {
		t.Errorf("the run staged %d files; a refused folder is asked before anything is read", len(sf.staged))
	}
	if rp.called {
		t.Error("the original was swapped")
	}
	if got := sum(t, outsideSrc); got != before {
		t.Error("the file outside the mount changed; a refused folder must never be walked")
	}
}

// TestShareGoneBeforeReplaceKeepsTheOriginal: the share is asked again before a replace's first
// destructive move. A share that goes while the file is being encoded leaves the original in place
// and the job waiting, even though its new file was checked and measured (risk 1).
func TestShareGoneBeforeReplaceKeepsTheOriginal(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	before := sum(t, src)
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	rp := &fakeReplacer{}
	env := newEnv(m, sf, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	var asked int
	env.ShareDown = func(context.Context, string) bool {
		asked++
		return asked > 1 // up at the start, gone by the time the new file is ready
	}

	in := runInput(t, root, src)
	in.OnShare, in.SharePoint = true, root
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != flow.ReasonShareDropped {
		t.Fatalf("result = %+v, want requeue %s", res, flow.ReasonShareDropped)
	}
	if asked != 2 {
		t.Fatalf("the share was asked %d times, want once before the run and once before the replace", asked)
	}
	if len(sf.staged) != 1 {
		t.Fatalf("the run staged %d files; it should reach the encode before the share drops", len(sf.staged))
	}
	if rp.called {
		t.Error("the original was swapped over a dropped share")
	}
	if got := sum(t, src); got != before {
		t.Error("the original changed; the check must run before the first destructive move")
	}
}

// TestShareGoneJustBeforeReplaceKeepsTheOriginal: the post-encode check answered while the share was
// up, and the share went between it and the replace. The run asks again before the first destructive
// move, so nothing is replaced, the original is the same bytes, and the job waits (risk 1, review #941).
func TestShareGoneJustBeforeReplaceKeepsTheOriginal(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	before := sum(t, src)
	out := filepath.Join(root, "clip-shrunk.mkv")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	rp := &fakeReplacer{}
	env := newEnv(m, sf, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	var asked int
	env.ShareDown = func(context.Context, string) bool {
		asked++
		return asked > 2 // up before the run and after the encode, gone before the replace
	}

	in := runInput(t, root, src)
	in.OnShare, in.SharePoint = true, root
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != flow.ReasonShareDropped {
		t.Fatalf("result = %+v, want requeue %s", res, flow.ReasonShareDropped)
	}
	if asked != 3 {
		t.Fatalf("the share was asked %d times, want three: before the run, after the encode, and before the replace", asked)
	}
	if len(sf.staged) != 1 {
		t.Fatalf("the run staged %d files; it should reach the size check before the share drops", len(sf.staged))
	}
	if rp.called {
		t.Error("the original was swapped over a dropped share")
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a new file was placed at %s (%v); a dropped share must place nothing", out, err)
	}
	if got := sum(t, src); got != before {
		t.Error("the original changed; the check must run before the first destructive move")
	}
}

// TestShareGoneDuringTheEncodeWaitsNotFails: the staging folder sits beside its destination, so for
// a share library the encoder writes onto the share. A share pulled while the encoder runs breaks
// the steps after it (the result probe, the size stat), which would fail the file for the share's
// fault. The run asks the share again as soon as the encode ends, so the job waits and the original
// is untouched — the same requeue a share that is down before the run gets (risk 1).
func TestShareGoneDuringTheEncodeWaitsNotFails(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	before := sum(t, src)
	m := &fake.Media{
		Probes: map[string]media.Info{src: info},
		Runs:   []fake.RunScript{{Err: errors.New("input/output error")}},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	rp := &fakeReplacer{}
	env := newEnv(m, sf, &recorder{}, replaceFlow(t), nil)
	env.Replacer = rp
	var asked int
	env.ShareDown = func(context.Context, string) bool {
		asked++
		return asked > 1 // up at the start, gone while the encoder runs
	}

	in := runInput(t, root, src)
	in.OnShare, in.SharePoint = true, root
	res := flow.Run(context.Background(), in, env)
	if res.Outcome != flow.OutcomeRequeue || res.Reason != flow.ReasonShareDropped {
		t.Fatalf("result = %+v, want requeue %s", res, flow.ReasonShareDropped)
	}
	if rp.called {
		t.Error("the original was swapped over a dropped share")
	}
	if got := sum(t, src); got != before {
		t.Error("the original changed; a file whose share went must wait, not fail")
	}
}

// TestTheNextAttemptRemovesTheStagingFolderADropLeft: a share that went while the file was being encoded leaves
// the attempt's staging folder on the share, because the run's own cleanup could not reach it. The job's next
// attempt clears it before it stages, and says so on the job log; another job staging the same film beside it
// keeps its own folder (S3-7 slice 5).
func TestTheNextAttemptRemovesTheStagingFolderADropLeft(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	want := filepath.Join(root, "clip-shrunk.mkv")
	left, err := safety.StageIn(root, want, 42)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left.Path, bytes.Repeat([]byte("half"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	// The same film staged for another job: its folder is not this job's to remove.
	other, err := safety.StageIn(root, want, 43)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(other.Folder) })
	if err := os.WriteFile(other.Path, []byte("still encoding"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := &fake.Media{Probes: map[string]media.Info{src: info, want: info}}
	bus := &recorder{}
	env := newEnv(m, &fakeSafety{verify: safety.Verdict{OK: true}}, bus, starterFlow(t), nil)
	res := flow.Run(context.Background(), runInput(t, root, src), env)
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v, want the file converted", res)
	}
	if _, err := os.Lstat(left.Folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the staging folder the dropped share left is still there: %v", err)
	}
	if _, err := os.Stat(other.Folder); err != nil {
		t.Fatalf("another job's staging folder was removed: %v", err)
	}
	var said bool
	for _, ev := range bus.all() {
		if ev.Kind == events.KindMove && ev.Data["from"] == left.Folder {
			said = true
		}
	}
	if !said {
		t.Errorf("the job log does not say the leftover was removed")
	}
}

// TestTryNeverAsksTheShare: a try has no job to requeue, so it carries no share check and runs on
// the file the person picked (the check belongs to the library run).
func TestTryNeverAsksTheShare(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	env := newEnv(m, &fakeSafety{verify: safety.Verdict{OK: true}}, &recorder{}, replaceFlow(t), nil)
	var asked int
	env.ShareDown = func(context.Context, string) bool {
		asked++
		return true
	}
	in := runInput(t, root, src)
	in.Try = true
	res := flow.Run(context.Background(), in, env)
	if asked != 0 {
		t.Fatalf("a try asked the share %d times", asked)
	}
	if res.Outcome == flow.OutcomeRequeue {
		t.Fatalf("result = %+v, want a try result rather than a requeue", res)
	}
}
