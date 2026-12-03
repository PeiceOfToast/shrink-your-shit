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
