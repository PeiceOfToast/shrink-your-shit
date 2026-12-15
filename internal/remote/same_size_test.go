// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// TestResultOfSameSizeKeepCarriesBothSizes: a remote size-rule keep of the same size records both sizes, so the job
// line says "Same size · original kept" on this path as it does on the local worker's. A guard, not a red test: the
// sizes were already carried; the line change is in the jobs package.
func TestResultOfSameSizeKeepCarriesBothSizes(t *testing.T) {
	out := ResultOf(flow.Result{Outcome: flow.OutcomeBiggerKept, SizeBefore: 100, SizeAfter: 100, Reason: "size.not_smaller"})
	if out.Outcome != string(flow.OutcomeBiggerKept) || out.SizeBefore != 100 || out.SizeAfter != 100 {
		t.Errorf("result = %+v; want bigger_kept with sizes 100 and 100", out)
	}
}
