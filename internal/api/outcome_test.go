// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// result.outcome is the contract's four values (types.ts JobResult), never a flow code. A row stored by the older
// remote path keeps the flow code, so every code the queue can hold maps here, at the API edge.
func TestOutcomeOfNamesTheContractsValues(t *testing.T) {
	cases := []struct {
		name   string
		stored string
		state  jobs.State
		want   string
	}{
		{"smaller stays smaller", "smaller", jobs.Done, "smaller"},
		{"bigger_kept stays bigger_kept", "bigger_kept", jobs.Done, "bigger_kept"},
		{"skip becomes skipped", "skip", jobs.Skipped, "skipped"},
		{"fatal becomes failed", "fatal", jobs.Failed, "failed"},
		{"may_pass becomes failed", "may_pass", jobs.RetryWait, "failed"},
		{"cancelled is null", "cancelled", jobs.Cancelled, ""},
		{"requeue is null", "requeue", jobs.Waiting, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := outcomeOf(jobs.Job{Outcome: tc.stored, State: tc.state}); got != tc.want {
				t.Errorf("outcomeOf(stored %q, state %q) = %q, want %q", tc.stored, tc.state, got, tc.want)
			}
		})
	}
}

// A row with no stored outcome still reads its state, as before: a skipped or failed job says so.
func TestOutcomeOfWithNoStoredOutcomeReadsTheState(t *testing.T) {
	if got := outcomeOf(jobs.Job{State: jobs.Skipped}); got != "skipped" {
		t.Errorf("skipped with no outcome = %q, want skipped", got)
	}
	if got := outcomeOf(jobs.Job{State: jobs.Failed}); got != "failed" {
		t.Errorf("failed with no outcome = %q, want failed", got)
	}
	if got := outcomeOf(jobs.Job{State: jobs.Done}); got != "" {
		t.Errorf("done with no outcome = %q, want null", got)
	}
}

// A skipped job whose row holds the flow code "skip" (written by the older remote path) answers the contract's
// "skipped", and its golden is the page's own answer.
func TestContractGoldenForAJobStoredWithAFlowCode(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictSkip, Outcome: "skip", SkipReason: "file.shared",
		Reason: "The file has more than one name, so it is left alone.",
	}); err != nil {
		t.Fatalf("finish skipped: %v", err)
	}
	path := fmt.Sprintf("/api/v2/jobs/%d", f.waiting)
	rec := f.get(path)
	// The stored "skip" reaches the page as the contract's "skipped", and the state agrees (#1014 review).
	var body struct {
		Job struct {
			State  string `json:"state"`
			Result struct {
				Outcome *string `json:"outcome"`
			} `json:"result"`
		} `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v (%s)", path, err, rec.Body.String())
	}
	if body.Job.Result.Outcome == nil || *body.Job.Result.Outcome != "skipped" || body.Job.State != "skipped" {
		t.Fatalf("job = state %q, outcome %v; want state skipped and outcome skipped (body %s)",
			body.Job.State, body.Job.Result.Outcome, rec.Body.String())
	}
	writeGolden(t, "job-raw-outcome", "JobDetail", http.MethodGet, path, scrubJobs(f, rec))
}

// scrubJobs shows the library folder as /videos, as the other job goldens do.
func scrubJobs(f *jobsFixture, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	out.Code = rec.Code
	out.Body.WriteString(strings.ReplaceAll(rec.Body.String(), f.videos, "/videos"))
	return out
}

// TestBiggerReplacedResultGolden: a job whose bigger result the workflow replaced anyway reaches the page as
// bigger_replaced, and its result is pinned as a JobResult golden (the UI union must carry that outcome).
func TestBiggerReplacedResultGolden(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	j, err := f.q.Claim(ctx, "local", jobs.ClaimOptions{})
	if err != nil || j == nil || j.ID != f.waiting {
		t.Fatalf("claim the waiting job: %+v, %v", j, err)
	}
	// The swap replaced the original, as a Replace save does, so the golden reads originalLeftInPlace false.
	markReplaced(t, f.e, j.ID)
	if err := f.q.Finish(ctx, j.ID, j.Attempt, jobs.Result{
		Verdict: jobs.VerdictDone, Outcome: "bigger_replaced", SizeBefore: 1000, SizeAfter: 1200,
		Reason: "Replaced; the new file is 200 B bigger (you chose to replace anyway).",
	}); err != nil {
		t.Fatalf("finish replaced anyway: %v", err)
	}
	path := fmt.Sprintf("/api/v2/jobs/%d", f.waiting)
	rec := f.get(path)
	var body struct {
		Job struct {
			Result json.RawMessage `json:"result"`
		} `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Job.Result) == 0 {
		t.Fatalf("decode %s: %v (%s)", path, err, rec.Body.String())
	}
	var outcome struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(body.Job.Result, &outcome); err != nil || outcome.Outcome != "bigger_replaced" {
		t.Fatalf("result = %s; want outcome bigger_replaced", body.Job.Result)
	}
	result := httptest.NewRecorder()
	result.WriteHeader(http.StatusOK)
	result.Body.Write(body.Job.Result)
	writeGolden(t, "job-result-bigger-replaced", "JobResult", http.MethodGet, path, result)
}
