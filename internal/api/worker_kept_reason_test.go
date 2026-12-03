// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// A remote run that ends bigger_kept because a check said no reaches the server with the check's reason and code, so
// the job's record says why the original was kept, as a local run's does (worker/settle.go). The result is built by
// the worker's own mapping (remote.ResultOf) and posted through the real finish route.
func TestRemoteCheckKeptOriginalKeepsItsReason(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(jobID, 10) {
		t.Fatalf("the claim = %+v; want job %d", c.Job, jobID)
	}

	const message = "The new file failed the quality check, so the original was kept."
	wire := remote.ResultOf(flow.Result{
		Outcome: flow.OutcomeBiggerKept, SizeBefore: 1000, Reason: "check.quality", Message: message,
	})
	rec := finishAs(t, e, a.Token, remote.FinishCall{
		ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID, Result: wire,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}

	var reason, code, outcome string
	if err := e.db.Read().QueryRow(`SELECT COALESCE(reason, ''), COALESCE(failure_code, ''), COALESCE(outcome, '')
		FROM jobs WHERE id = ?`, jobID).Scan(&reason, &code, &outcome); err != nil {
		t.Fatal(err)
	}
	if reason != message || code != "check.quality" || outcome != "bigger_kept" {
		t.Errorf("the job record = reason %q, code %q, outcome %q; want the check's message, check.quality, bigger_kept",
			reason, code, outcome)
	}
}
