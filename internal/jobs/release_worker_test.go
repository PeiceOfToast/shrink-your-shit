// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A removed worker's jobs go back as an expired lease would put them, except a job it is finishing: a finish holds its
// lease for its commit, past a renew's window, and that job is left to the finish.

func TestReleaseWorkerLeavesAFinishingJobToItsFinish(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	env.enqueue(t, 1, 1)
	env.enqueue(t, 2, 1)
	now := env.clk.now()
	renewing, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-renewing", LeaseUntil: now.Add(time.Minute)})
	if err != nil || renewing == nil {
		t.Fatalf("claim = %+v, %v", renewing, err)
	}
	// A finish holds its lease for its commit: longer than the minute a renew gives.
	finishing, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-finishing", LeaseUntil: now.Add(6 * time.Minute)})
	if err != nil || finishing == nil {
		t.Fatalf("claim = %+v, %v", finishing, err)
	}

	moved, err := env.q.ReleaseWorker(ctx, "w1", "its worker was removed", time.Minute)
	if err != nil || len(moved) != 1 || moved[0].ID != renewing.ID {
		t.Fatalf("release moved %+v, %v; want only the renewing job %d", moved, err, renewing.ID)
	}
	if state, _, tries := env.leaseJob(t, renewing.ID); state != Waiting || tries != 0 {
		t.Errorf("the renewing job = %s with %d tries; want waiting with no try", state, tries)
	}
	if state := env.stateOf(t, finishing.ID); state != Running {
		t.Fatalf("the finishing job = %s; want running under its finish", state)
	}
	if leaseID, _ := env.leaseOf(t, finishing.ID); leaseID != "lease-finishing" {
		t.Errorf("the finishing job's lease = %q; want lease-finishing untouched", leaseID)
	}

	// Still held by the finish a while later, and a second release leaves it alone.
	env.clk.advance(30 * time.Second)
	if moved, err := env.q.ReleaseWorker(ctx, "w1", "its worker was removed", time.Minute); err != nil || len(moved) != 0 {
		t.Fatalf("a second release moved %+v, %v; want nothing", moved, err)
	}
}

// The requeue a release makes is fenced on the worker and the lease it listed: a job another worker has since claimed
// is never put back by that release, even though it is running.
func TestReleaseWorkerFenceLeavesAJobAnotherWorkerClaimed(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	until := env.clk.now().Add(time.Minute)
	if job, err := env.q.Claim(ctx, "w2", ClaimOptions{LeaseID: "lease-w2", LeaseUntil: until}); err != nil || job == nil {
		t.Fatalf("claim by w2 = %+v, %v", job, err)
	}

	// Each guard alone refuses the requeue: the right lease under the wrong worker, and the right worker under a lease
	// that is not the job's.
	for _, c := range []struct {
		name, worker, lease string
	}{
		{"the wrong worker", "w1", "lease-w2"},
		{"the wrong lease", "w2", "lease-old"},
	} {
		cond, args := releaseFence(c.worker, c.lease, ms(until))
		err := env.q.requeueWhere(ctx, id, "its worker was removed", cond, args)
		var changed *ErrChangedSince
		if !errors.As(err, &changed) {
			t.Fatalf("a requeue under %s = %v; want ErrChangedSince", c.name, err)
		}
	}
	if state := env.stateOf(t, id); state != Running {
		t.Errorf("the job = %s; want still running", state)
	}
	if leaseID, _ := env.leaseOf(t, id); leaseID != "lease-w2" {
		t.Errorf("the job's lease = %q; want lease-w2 untouched", leaseID)
	}
	var worker string
	if err := env.db.Read().QueryRow(`SELECT COALESCE(worker_id, '') FROM jobs WHERE id = ?`, id).Scan(&worker); err != nil || worker != "w2" {
		t.Errorf("the job's worker = %q, %v; want w2", worker, err)
	}
}

// A claim by a worker the workers table no longer holds is refused in the claim's own write, so a removal that
// committed first leaves no job leased to it.
func TestAClaimForAWorkerThatIsGoneIsRefused(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	env.exec(t, `CREATE TABLE workers (id TEXT PRIMARY KEY)`)
	env.exec(t, `INSERT INTO workers (id) VALUES ('w1')`)
	id := env.enqueue(t, 1, 1)
	until := env.clk.now().Add(time.Minute)

	_, err := env.q.Claim(ctx, "gone", ClaimOptions{LeaseID: "lease-gone", LeaseUntil: until, Registered: true})
	if !errors.Is(err, ErrWorkerGone) {
		t.Fatalf("a claim by a removed worker = %v; want ErrWorkerGone", err)
	}
	if state := env.stateOf(t, id); state != Waiting {
		t.Errorf("the job after the refused claim = %s; want waiting", state)
	}
	if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-w1", LeaseUntil: until, Registered: true}); err != nil || job == nil {
		t.Errorf("a claim by a registered worker = %+v, %v; want the job", job, err)
	}
}
