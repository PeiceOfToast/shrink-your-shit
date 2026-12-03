// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"context"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// TestRunReplaceSaysWhenTheTrashChanged: a replace that trashed the original — or left it there after a put-back
// that failed — says so once, so a page showing the trash refetches; a refusal that never touched the trash says
// nothing (live-events-api.md v4).
func TestRunReplaceSaysWhenTheTrashChanged(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"swapped", nil, 1},
		{"swap done, record not settled", safety.ErrRecordNotSettled, 1},
		{"put-back failed", safety.ErrPutBackFailed, 1},
		{"stranger in the trash", safety.ErrStrangerInTrash, 1},
		{"original changed", safety.ErrSourceChanged, 0},
		{"hard-linked original", safety.ErrSharedSource, 0},
		{"no trash folder", safety.ErrNoTrash, 0},
		{"read-only library", safety.ErrReadOnlyLibrary, 0},
		{"swap failed", safety.ErrSwapFailed, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, src, info := libraryFile(t, "clip.mkv", "h264")
			m := &fake.Media{Probes: map[string]media.Info{src: info}}
			sf := &fakeSafety{verify: safety.Verdict{OK: true}}
			env := newEnv(m, sf, &recorder{}, replaceFlow(t), nil)
			env.Replacer = &fakeReplacer{err: c.err}
			calls := 0
			env.Trashed = func() { calls++ }
			flow.Run(context.Background(), runInput(t, root, src), env)
			if calls != c.want {
				t.Errorf("the trash was said to change %d times, want %d", calls, c.want)
			}
		})
	}
}
