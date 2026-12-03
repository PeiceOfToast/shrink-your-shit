// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The stall watch (L-REM-5): a remote encode that keeps renewing its lease but does not move is frozen, and the
// server stops it by taking the job back. An encode that is moving, or a run between encodes, is never judged.

// renewStep is half a lease, so a renew every step keeps the lease alive: only the position can make the server act,
// never the lease sweep.
const renewStep = remote.LeaseFor / 2

// renewsToStall is how many steps of one position reach StallAfter.
const renewsToStall = int(remote.StallAfter / renewStep)

// stallBody is the worker's renew for the claimed job, carrying the encode's position when it is not nil.
func stallBody(c remote.ClaimAnswer, p *remote.Progress) remote.RenewCall {
	return remote.RenewCall{ID: c.Job.ID, Attempt: c.Job.Attempt, LeaseID: c.Job.LeaseID, Progress: p}
}

// TestAFrozenEncodeIsStoppedAndItsFileGoesBack: the same position is reported for StallAfter while the lease keeps
// being renewed, so the lease is never what ran out. The renew that crosses the patience answers lease_gone, the job
// is waiting with no lease and no try, and its History line says it was stopped for making no progress.
func TestAFrozenEncodeIsStoppedAndItsFileGoesBack(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	requeued, stopRequeued := e.bus.Subscribe(events.Filter{Kind: events.KindRequeued})
	defer stopRequeued()

	frozen := &remote.Progress{OutTimeUs: 5_000_000, Size: 1_000_000}
	if rec := renewAs(t, e, a.Token, stallBody(c, frozen)); rec.Code != http.StatusOK {
		t.Fatalf("the first renew = %d %s", rec.Code, rec.Body)
	}
	for i := 1; i < renewsToStall; i++ {
		e.clock.Advance(renewStep)
		if rec := renewAs(t, e, a.Token, stallBody(c, frozen)); rec.Code != http.StatusOK {
			t.Fatalf("renew %d of a frozen encode = %d %s; the lease was kept alive, so it is not the sweep",
				i, rec.Code, rec.Body)
		}
	}
	e.clock.Advance(renewStep)
	rec := renewAs(t, e, a.Token, stallBody(c, frozen))
	if rec.Code != http.StatusConflict || !jsonHas(rec, `"code":"lease_gone"`) {
		t.Fatalf("the renew past %s of one position = %d %s; want 409 lease_gone", remote.StallAfter, rec.Code, rec.Body)
	}

	state, at, leaseID, tries := jobLease(t, e, jobID)
	if state != "waiting" || at != nil || leaseID != "" || tries != 0 {
		t.Errorf("after the stall the job = %s, lease %q until %v, %d tries; want waiting with no lease and no try",
			state, leaseID, at, tries)
	}
	ev := nextLeaseEvent(t, requeued, events.KindRequeued)
	if ev.JobID != jobID || ev.Reason != stallWhy() {
		t.Errorf("the job's History line = %+v; want the stall line %q", ev, stallWhy())
	}
}

// TestAnEncodeThatMovesAndOneBetweenEncodesAreNeverStopped: a position that moves (including one that goes back, as
// a ladder restarting a rung does) restarts the patience, and a renew with no progress is a run between encodes.
// A position reported again after an encode ended starts a fresh wait: the time spent uploading is not the encode's.
func TestAnEncodeThatMovesAndOneBetweenEncodesAreNeverStopped(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))

	// A moving encode: a renew every step, each with a position that moved (3,000,000 → 2,000,000 is a rung
	// restarting), and the run is never stopped even though it takes longer than StallAfter altogether. A position
	// repeats only every six steps, far inside the patience.
	moves := []int64{1_000_000, 2_000_000, 3_000_000, 2_000_000, 2_500_000, 4_000_000}
	var last remote.Progress
	for i := 0; i <= renewsToStall; i++ {
		e.clock.Advance(renewStep)
		last = remote.Progress{OutTimeUs: moves[i%len(moves)], Size: 1_000_000}
		if rec := renewAs(t, e, a.Token, stallBody(c, &last)); rec.Code != http.StatusOK {
			t.Fatalf("renew %d of a moving encode = %d %s", i, rec.Code, rec.Body)
		}
	}

	// Between encodes there is no position to judge, however long the upload takes.
	for i := 0; i <= renewsToStall; i++ {
		e.clock.Advance(renewStep)
		if rec := renewAs(t, e, a.Token, stallBody(c, nil)); rec.Code != http.StatusOK {
			t.Fatalf("renew %d between encodes = %d %s", i, rec.Code, rec.Body)
		}
	}

	// The next encode can land on the position the last one ended at: that is a new wait, not the old one's clock.
	if rec := renewAs(t, e, a.Token, stallBody(c, &last)); rec.Code != http.StatusOK {
		t.Fatalf("the first renew of the next encode = %d %s; its position is not the previous encode's clock",
			rec.Code, rec.Body)
	}
	e.clock.Advance(remote.LeaseFor / 2)
	moved := remote.Progress{OutTimeUs: last.OutTimeUs + 1000, Size: last.Size}
	if rec := renewAs(t, e, a.Token, stallBody(c, &moved)); rec.Code != http.StatusOK {
		t.Fatalf("a moved renew right after = %d %s", rec.Code, rec.Body)
	}
}

// TestAnEncodeThatGoesBackwardsIsWorking: a ladder that restarts a rung reports a lower position, and that is a
// live encode, not a frozen one. The clock restarts at the lower position, so holding it for the patience is not
// measured from the higher one.
func TestAnEncodeThatGoesBackwardsIsWorking(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))

	high := remote.Progress{OutTimeUs: 5_000_000, Size: 1_000_000}
	if rec := renewAs(t, e, a.Token, stallBody(c, &high)); rec.Code != http.StatusOK {
		t.Fatalf("the first renew = %d %s", rec.Code, rec.Body)
	}
	// Just under the patience at the high position: the first rung was working.
	for i := 1; i < renewsToStall; i++ {
		e.clock.Advance(renewStep)
		if rec := renewAs(t, e, a.Token, stallBody(c, &high)); rec.Code != http.StatusOK {
			t.Fatalf("renew %d at the high position = %d %s", i, rec.Code, rec.Body)
		}
	}
	// The ladder restarts a rung: the position goes back, and the wait starts again from here.
	back := remote.Progress{OutTimeUs: 4_000_000, Size: 1_000_000}
	e.clock.Advance(renewStep)
	if rec := renewAs(t, e, a.Token, stallBody(c, &back)); rec.Code != http.StatusOK {
		t.Fatalf("the renew that went backwards = %d %s; a restarted rung is a working encode", rec.Code, rec.Body)
	}
	for i := 1; i < renewsToStall; i++ {
		e.clock.Advance(renewStep)
		if rec := renewAs(t, e, a.Token, stallBody(c, &back)); rec.Code != http.StatusOK {
			t.Fatalf("renew %d at the restarted position = %d %s; its wait began at the backwards move",
				i, rec.Code, rec.Body)
		}
	}
}
