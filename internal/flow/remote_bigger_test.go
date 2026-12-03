// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"context"
	"os"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// A remote run is a stage-only run, then the server's own commit. The worker never applies the size rule to a staged
// file (run.go returns before it), so a bigger result is reported smaller with its file; the server's commit applies
// the rule from the workflow's stored revision and replaces only when that workflow replaces anyway. This runs the real
// commit, with no stub, through both answers.
func remoteBiggerRun(t *testing.T, f flow.Flow) (rp *fakeReplacer, committed flow.Result) {
	t.Helper()
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := runInput(t, root, src)
	in.Size = 1 // the staged result is bigger than this one-byte original
	in.StageOnly = true
	m := &fake.Media{Probes: map[string]media.Info{src: info}}
	worker := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(context.Background(), in, newEnv(m, worker, &recorder{}, f, nil))
	if res.Outcome != flow.OutcomeSmaller || res.Staged == nil {
		t.Fatalf("stage-only run = %q (%s) staged %v; want smaller with a staged file", res.Outcome, res.Reason, res.Staged)
	}
	if worker.placedTo != "" {
		t.Fatalf("a stage-only run placed %q; only the server commits", worker.placedTo)
	}
	server := &fakeSafety{}
	env := newEnv(&fake.Media{}, server, &recorder{}, f, nil)
	rp = &fakeReplacer{}
	env.Replacer = rp
	committed = flow.Commit(context.Background(), flow.CommitInput{
		RunInput: in, Staged: *res.Staged,
	}, env)
	return rp, committed
}

// Replace anyway: the bigger staged file is placed over the original and the commit says so, so the job settles done
// with bigger_replaced.
func TestRemoteRunReplaceAnywayPlacesABiggerFile(t *testing.T) {
	rp, committed := remoteBiggerRun(t, setWhenBigger(t, copyFlow(t)))
	if committed.Outcome != flow.OutcomeBiggerReplaced {
		t.Fatalf("commit = %q (%s); want bigger_replaced", committed.Outcome, committed.Reason)
	}
	if !rp.called {
		t.Errorf("the swap was not asked for; replace anyway must place the staged file")
	}
}

// Keep (the default whenBigger): the same bigger staged file is refused by the commit, the original is kept, and
// nothing is swapped in.
func TestRemoteRunKeepLeavesTheOriginalForABiggerFile(t *testing.T) {
	rp, committed := remoteBiggerRun(t, setReplace(t, copyFlow(t)))
	if committed.Outcome != flow.OutcomeBiggerKept || committed.Reason != "size.not_smaller" {
		t.Fatalf("commit = %q (%s); want bigger_kept size.not_smaller", committed.Outcome, committed.Reason)
	}
	if rp.called {
		t.Errorf("the swap ran for a bigger file the workflow keeps; the original must stay")
	}
}
