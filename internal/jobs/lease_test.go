// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// The lease a paired machine holds on its job (remote workers PR 3): the claim writes it, a renew extends it, and
// a lease that ran out puts the job back to waiting exactly once without counting a try.

// leaseOf reads a job's lease. Its id empty means the row carries none.
func (e *testEnv) leaseOf(t *testing.T, id int64) (string, *time.Time) {
	t.Helper()
	var leaseID sql.NullString
	var until sql.NullInt64
	if err := e.db.Read().QueryRow(`SELECT lease_id, lease_until FROM jobs WHERE id = ?`, id).
		Scan(&leaseID, &until); err != nil {
		t.Fatal(err)
	}
	if !until.Valid {
		return leaseID.String, nil
	}
	at := fromMS(until.Int64)
	return leaseID.String, &at
}

// leaseJob reads the fields a moved job must have left behind: its state, who holds it, and its tries. It fails
// the test if the row still carries a lease.
func (e *testEnv) leaseJob(t *testing.T, id int64) (State, string, int) {
	t.Helper()
	var state string
	var worker string
	var tries int
	if err := e.db.Read().QueryRow(`SELECT state, COALESCE(worker_id, ''), tries
		FROM jobs WHERE id = ?`, id).Scan(&state, &worker, &tries); err != nil {
		t.Fatal(err)
	}
	if leaseID, _ := e.leaseOf(t, id); leaseID != "" {
		t.Fatalf("job %d still carries lease %q", id, leaseID)
	}
	return State(state), worker, tries
}

// attemptOutcomeOf is the attempt row's outcome, and whether it is closed.
func (e *testEnv) attemptOutcomeOf(t *testing.T, id int64, attempt int) (string, bool, string) {
	t.Helper()
	var outcome, failure string
	var closed int
	if err := e.db.Read().QueryRow(`SELECT COALESCE(outcome, ''), COALESCE(failure, ''),
		CASE WHEN finished_at IS NULL THEN 0 ELSE 1 END
		FROM job_attempts WHERE job_id = ? AND attempt = ?`, id, attempt).
		Scan(&outcome, &failure, &closed); err != nil {
		t.Fatal(err)
	}
	return outcome, closed == 1, failure
}

// nextEvent waits for one event matching filter, and fails the test when it does not come.
func nextEvent(t *testing.T, ch <-chan events.Event, want events.Kind) events.Event {
	t.Helper()
	for {
		select {
		case ev := <-ch:
			if ev.Kind == want {
				return ev
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no %s event", want)
		}
	}
}

// noEvent fails the test when an event matching filter arrives inside a short wait.
func noEvent(t *testing.T, ch <-chan events.Event) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected event %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestExpiredLeaseRequeuesOnceWithoutATry(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	requeued, stop := env.bus.Subscribe(events.Filter{Kind: events.KindRequeued})
	defer stop()
	until := env.clk.now().Add(time.Minute)
	job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-1", LeaseUntil: until})
	if err != nil || job == nil || job.ID != id {
		t.Fatalf("claim = %+v, %v", job, err)
	}
	if leaseID, at := env.leaseOf(t, id); leaseID != "lease-1" || at == nil || !at.Equal(until) {
		t.Fatalf("the claim's lease = %q until %v; want lease-1 until %v", leaseID, at, until)
	}

	// A live lease stays: nothing moves before it runs out.
	env.clk.advance(59 * time.Second)
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || moved != 0 {
		t.Fatalf("a sweep inside the lease moved %d, %v; want 0", moved, err)
	}

	// A renew extends it, and the sweep still leaves the job alone.
	if err := env.q.RenewLease(ctx, id, job.Attempt, "lease-1", env.clk.now().Add(time.Minute)); err != nil {
		t.Fatalf("renew: %v", err)
	}
	env.clk.advance(59 * time.Second)
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || moved != 0 {
		t.Fatalf("a sweep after a renew moved %d, %v; want 0", moved, err)
	}

	// Two seconds past the renewed lease, the job goes back to waiting: no try counted, the attempt closed
	// requeued, and the second sweep finds nothing.
	env.clk.advance(2 * time.Second)
	moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering")
	if err != nil || moved != 1 {
		t.Fatalf("the sweep moved %d, %v; want 1", moved, err)
	}
	state, worker, tries := env.leaseJob(t, id)
	if state != Waiting || worker != "" || tries != 0 {
		t.Errorf("after the sweep: %s by %q, %d tries; want waiting by nobody with no try", state, worker, tries)
	}
	if outcome, closed, failure := env.attemptOutcomeOf(t, id, job.Attempt); outcome != "requeued" || !closed || failure != "its worker stopped answering" {
		t.Errorf("the attempt row = %q closed %v (%q); want requeued", outcome, closed, failure)
	}
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || moved != 0 {
		t.Fatalf("the second sweep moved %d, %v; want 0", moved, err)
	}
	ev := nextEvent(t, requeued, events.KindRequeued)
	if ev.JobID != id || ev.Reason != "its worker stopped answering" {
		t.Errorf("the History line = %+v", ev)
	}
	noEvent(t, requeued)
}

func TestRenewAndFinishRequireTheLease(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-1", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || job == nil {
		t.Fatalf("claim = %+v, %v", job, err)
	}
	env.clk.advance(time.Minute + time.Second)

	// A lease that ran out is gone, and a renew does not bring it back.
	if err := env.q.RenewLease(ctx, id, job.Attempt, "lease-1", env.clk.now().Add(time.Minute)); !errors.Is(err, ErrLeaseGone) {
		t.Fatalf("renew on a lapsed lease = %v; want ErrLeaseGone", err)
	}
	// A finish on it is refused before anything is written, and the job is still running: the expiry sweep,
	// not the late report, decides what happens to it.
	if err := env.q.FinishLeased(ctx, id, job.Attempt, "lease-1", Result{Verdict: VerdictDone, Outcome: "smaller"}); !errors.Is(err, ErrLeaseGone) {
		t.Fatalf("finish on a lapsed lease = %v; want ErrLeaseGone", err)
	}
	if state := env.stateOf(t, id); state != Running {
		t.Fatalf("the job after a late finish = %s; want running until the sweep", state)
	}

	// The sweep puts it back; the same finish is refused again and the job is claimable.
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || moved != 1 {
		t.Fatalf("the sweep moved %d, %v; want 1", moved, err)
	}
	if err := env.q.FinishLeased(ctx, id, job.Attempt, "lease-1", Result{Verdict: VerdictDone, Outcome: "smaller"}); !errors.Is(err, ErrLeaseGone) {
		t.Fatalf("finish after the sweep = %v; want ErrLeaseGone", err)
	}
	if state := env.stateOf(t, id); state != Waiting {
		t.Fatalf("the job after the refused finish = %s; want waiting", state)
	}

	// A new claim takes it with a new lease and attempt; the old finish is still refused, and the new one lands.
	next, err := env.q.Claim(ctx, "w2", ClaimOptions{LeaseID: "lease-2", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || next == nil || next.ID != id || next.Attempt != 2 {
		t.Fatalf("the next claim = %+v, %v; want job %d attempt 2", next, err, id)
	}
	if err := env.q.FinishLeased(ctx, id, job.Attempt, "lease-1", Result{Verdict: VerdictDone, Outcome: "smaller"}); !errors.Is(err, ErrLeaseGone) {
		t.Fatalf("the first worker's late finish = %v; want ErrLeaseGone", err)
	}
	if err := env.q.FinishLeased(ctx, id, next.Attempt, "lease-2", Result{Verdict: VerdictDone, Outcome: "smaller"}); err != nil {
		t.Fatalf("the lease holder's finish: %v", err)
	}
	state, worker, _ := env.leaseJob(t, id)
	if state != Done || worker != "" {
		t.Errorf("the finished job = %s by %q; want done", state, worker)
	}
}

func TestRecoverLeavesALeasedJobRunning(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	localID := env.enqueue(t, 1, 1)
	remoteID := env.enqueue(t, 2, 1)
	// The newest is claimed over the wire with a lease; the other by this process, which holds none.
	remote, err := env.q.Claim(ctx, "paired", ClaimOptions{LeaseID: "lease-1", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || remote == nil || remote.ID != remoteID {
		t.Fatalf("the paired machine's claim = %+v, %v; want job %d", remote, err, remoteID)
	}
	local, err := env.q.Claim(ctx, "local", ClaimOptions{})
	if err != nil || local == nil || local.ID != localID {
		t.Fatalf("the local claim = %+v, %v; want job %d", local, err, localID)
	}

	// A restart recovers what this process held, and only that: the paired machine's job waits for its own
	// renew or the sweep, so a restart never steals it.
	if err := env.q.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if state := env.stateOf(t, localID); state != Waiting {
		t.Errorf("the local job after a restart = %s; want waiting", state)
	}
	if state := env.stateOf(t, remoteID); state != Running {
		t.Errorf("the paired machine's job after a restart = %s; want still running", state)
	}
	if leaseID, at := env.leaseOf(t, remoteID); leaseID != "lease-1" || at == nil {
		t.Errorf("the paired machine's lease after a restart = %q until %v; want lease-1", leaseID, at)
	}
	if worker := func() string {
		var w string
		if err := env.db.Read().QueryRow(`SELECT COALESCE(worker_id, '') FROM jobs WHERE id = ?`, remoteID).Scan(&w); err != nil {
			t.Fatal(err)
		}
		return w
	}(); worker != "paired" {
		t.Errorf("the paired machine's job is held by %q; want paired", worker)
	}
	if outcome, closed, _ := env.attemptOutcomeOf(t, remoteID, remote.Attempt); outcome != "" || closed {
		t.Errorf("the paired attempt after a restart = %q closed %v; want it left open", outcome, closed)
	}
}

// TestClaimWritesNoLeaseForTheLocalWorker pins the other half: this process's claim carries no lease, which is
// what tells Recover it may take the job back.
func TestClaimWritesNoLeaseForTheLocalWorker(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	if job, err := env.q.Claim(ctx, "local", ClaimOptions{}); err != nil || job == nil {
		t.Fatalf("claim = %+v, %v", job, err)
	}
	if leaseID, at := env.leaseOf(t, id); leaseID != "" || at != nil {
		t.Errorf("the local claim's lease = %q until %v; want none", leaseID, at)
	}
}
