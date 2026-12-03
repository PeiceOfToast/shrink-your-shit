// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// The local worker stores an outcome only for a done run (worker/settle.go); a skip, a failure or a stop leaves
// jobs.outcome empty and the job's state names it. The remote path stores the same vocabulary: only the two done
// values travel as the outcome, so the database holds one set of values whichever machine ran the job.
func TestResultOfStoresOnlyTheDoneOutcome(t *testing.T) {
	cases := []struct {
		outcome flow.Outcome
		want    string
	}{
		{flow.OutcomeSmaller, "smaller"},
		{flow.OutcomeBiggerKept, "bigger_kept"},
		{flow.OutcomeBiggerReplaced, "bigger_replaced"},
		{flow.OutcomeSkip, ""},
		{flow.OutcomeMayPass, ""},
		{flow.OutcomeFatal, ""},
		{flow.OutcomeCancelled, ""},
		{flow.OutcomeRequeue, ""},
	}
	for _, tc := range cases {
		t.Run(string(tc.outcome), func(t *testing.T) {
			if got := resultOf(flow.Result{Outcome: tc.outcome}).Outcome; got != tc.want {
				t.Errorf("resultOf(%q).Outcome = %q, want %q", tc.outcome, got, tc.want)
			}
		})
	}
}

// A check that kept the original says why: the remote result carries the same reason the local worker stores, and
// the code, so the job's decision line can show it. A size-rule keep (a new size is set) keeps no reason, as before.
func TestResultOfBiggerKeptCarriesTheCheckReason(t *testing.T) {
	check := resultOf(flow.Result{
		Outcome: flow.OutcomeBiggerKept, SizeBefore: 100, Reason: "check.quality",
		Message: "The new file failed the quality check, so the original was kept.",
	})
	if check.Reason != "The new file failed the quality check, so the original was kept." {
		t.Errorf("check reason = %q, want the check's message", check.Reason)
	}
	if check.Code != "check.quality" || check.Outcome != "bigger_kept" || check.Verdict != "done" {
		t.Errorf("check result = %+v, want code check.quality, outcome bigger_kept, verdict done", check)
	}

	size := resultOf(flow.Result{
		Outcome: flow.OutcomeBiggerKept, SizeBefore: 100, SizeAfter: 120, Reason: "size.not_smaller",
		Message: "The new file is not smaller, so the original was kept.",
	})
	if size.Reason != "" || size.Code != "size.not_smaller" {
		t.Errorf("size-rule result reason=%q code=%q, want empty reason and code size.not_smaller", size.Reason, size.Code)
	}
}
