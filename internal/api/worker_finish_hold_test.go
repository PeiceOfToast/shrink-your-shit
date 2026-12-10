// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// A staged finish holds its job's lease through its commit: the commit runs under that lease, so the lease must
// outlast the commit's whole bound, not only the result's write. The lease is read while the commit runs, after the
// finish has set it and before the commit returns.
func TestAStagedFinishHoldsItsLeaseThroughItsCommit(t *testing.T) {
	e, _, a, jobID, libPath, folder, ident := stagedSetup(t)
	const commitBound = 10 * time.Minute
	e.srv.commitTimeout = commitBound
	e.srv.recordWait = time.Second
	stagedPath := filepath.Join(folder, "out.mkv")
	before := e.clock.Now()
	var heldFor time.Duration
	e.commit = func(ctx context.Context, in flow.CommitInput) flow.Result {
		if _, at, _, _ := jobLease(t, e, jobID); at != nil {
			heldFor = at.Sub(before)
		}
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: in.Size, SizeAfter: ident.Size,
			OutputPath: filepath.Join(libPath, "one.mkv"), Message: "Saved one.mkv"}
	}
	e.ready()
	rec := aStagedFinish(t, e, a.Token, folder, stagedPath, ident)
	if rec.Code != http.StatusOK {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body)
	}
	if want := remote.LeaseFor + commitBound; heldFor < want {
		t.Fatalf("the lease while the commit ran held %v from the finish; want at least %v (LeaseFor + the commit's bound), "+
			"so a sweep cannot take the job back while its file is being placed", heldFor, want)
	}
}
