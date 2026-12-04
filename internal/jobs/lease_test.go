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
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || len(moved) != 0 {
		t.Fatalf("a sweep inside the lease moved %d, %v; want 0", len(moved), err)
	}

	// A renew extends it, and the sweep still leaves the job alone.
	if err := env.q.RenewLease(ctx, id, job.Attempt, "lease-1", env.clk.now().Add(time.Minute)); err != nil {
		t.Fatalf("renew: %v", err)
	}
	env.clk.advance(59 * time.Second)
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || len(moved) != 0 {
		t.Fatalf("a sweep after a renew moved %d, %v; want 0", len(moved), err)
	}

	// Two seconds past the renewed lease, the job goes back to waiting: no try counted, the attempt closed
	// requeued, and the second sweep finds nothing.
	env.clk.advance(2 * time.Second)
	moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering")
	if err != nil || len(moved) != 1 {
		t.Fatalf("the sweep moved %d, %v; want 1", len(moved), err)
	}
	state, worker, tries := env.leaseJob(t, id)
	if state != Waiting || worker != "" || tries != 0 {
		t.Errorf("after the sweep: %s by %q, %d tries; want waiting by nobody with no try", state, worker, tries)
	}
	if outcome, closed, failure := env.attemptOutcomeOf(t, id, job.Attempt); outcome != "requeued" || !closed || failure != "its worker stopped answering" {
		t.Errorf("the attempt row = %q closed %v (%q); want requeued", outcome, closed, failure)
	}
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || len(moved) != 0 {
		t.Fatalf("the second sweep moved %d, %v; want 0", len(moved), err)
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
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), "its worker stopped answering"); err != nil || len(moved) != 1 {
		t.Fatalf("the sweep moved %d, %v; want 1", len(moved), err)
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

// TestAStaleSweepCannotRequeueTheJobThatMovedOn pins the fence's other half: a sweep that read the queue, then
// lost the race, must not move the job again. One sweep reads lease-1 expired at T+61; another sweep requeues it
// and a new claim takes it under lease-2; then the first sweep's move lands. The fence names the lease that lapsed
// at the read time, so the move changes no row: it is ErrChangedSince and lease-2's run stays. Without the fence the
// move lands on a job already running under another lease and requeues it — the same file run twice.
func TestAStaleSweepCannotRequeueTheJobThatMovedOn(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	first, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-1", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || first == nil || first.ID != id {
		t.Fatalf("the first claim = %+v, %v", first, err)
	}
	requeued, stop := env.bus.Subscribe(events.Filter{Kind: events.KindRequeued})
	defer stop()

	// The first sweep reads the queue here, when lease-1 has run out: its ids are read once, and its fence keeps
	// this moment.
	env.clk.advance(time.Minute + time.Second)
	readAt := env.clk.now()

	// The second sweep gets there first. It puts the job back and the next claim takes it under lease-2.
	if moved, err := env.q.ExpireLeases(ctx, readAt, "its worker stopped answering"); err != nil || len(moved) != 1 {
		t.Fatalf("the second sweep moved %d, %v; want 1", len(moved), err)
	}
	nextEvent(t, requeued, events.KindRequeued) // the one lawful requeue line
	second, err := env.q.Claim(ctx, "w2", ClaimOptions{LeaseID: "lease-2", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || second == nil || second.ID != id || second.Attempt != 2 {
		t.Fatalf("the next claim = %+v, %v; want job %d attempt 2", second, err, id)
	}

	// Now the first sweep's move lands, with the fence it built from its read.
	err = env.q.requeue(ctx, id, "its worker stopped answering", &leaseFence{until: readAt})
	var changed *ErrChangedSince
	if !errors.As(err, &changed) {
		t.Fatalf("the stale sweep's move = %v; want ErrChangedSince: lease-2's run was requeued", err)
	}
	if changed.State != Running || changed.Verb != string(verbRequeue) {
		t.Errorf("ErrChangedSince = %+v; want a refused requeue of a running job", changed)
	}

	// The job still belongs to lease-2's run: running, held by w2, attempt 2 open and nothing closed as requeued.
	var state, worker string
	var attempt int
	if err := env.db.Read().QueryRow(`SELECT state, COALESCE(worker_id, ''), attempt FROM jobs WHERE id = ?`, id).
		Scan(&state, &worker, &attempt); err != nil {
		t.Fatal(err)
	}
	if state != string(Running) || worker != "w2" || attempt != 2 {
		t.Errorf("after the stale move: %s by %q attempt %d; want running by w2 attempt 2", state, worker, attempt)
	}
	if leaseID, at := env.leaseOf(t, id); leaseID != "lease-2" || at == nil || !at.After(readAt) {
		t.Errorf("after the stale move: lease %q until %v; want lease-2 still in the future", leaseID, at)
	}
	if outcome, closed, _ := env.attemptOutcomeOf(t, id, 2); outcome != "" || closed {
		t.Errorf("the second attempt = %q closed %v; want it left open", outcome, closed)
	}
	noEvent(t, requeued) // the stale move wrote no requeue line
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

// TestThreeLeaseLossesInARowEndTheJob: a worker that never answers costs the job its lease three times in a row. The
// first two losses put the job back as before; the third ends it failed with the code and the sentence the person
// acts on, instead of going round for ever (LeaseLostCap).
func TestThreeLeaseLossesInARowEndTheJob(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	const why = "its worker stopped answering"
	for n := 1; n < LeaseLostCap; n++ {
		job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-" + string(rune('0'+n)), LeaseUntil: env.clk.now().Add(time.Minute)})
		if err != nil || job == nil || job.ID != id {
			t.Fatalf("claim %d = %+v, %v", n, job, err)
		}
		env.clk.advance(2 * time.Minute)
		if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil || len(moved) != 1 {
			t.Fatalf("loss %d moved %d, %v; want 1 requeued", n, len(moved), err)
		}
		if state, _, _ := env.leaseJob(t, id); state != Waiting {
			t.Fatalf("after loss %d the job is %s; want waiting", n, state)
		}
	}
	job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-last", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || job == nil || job.ID != id {
		t.Fatalf("the last claim = %+v, %v", job, err)
	}
	env.clk.advance(2 * time.Minute)
	if _, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil {
		t.Fatalf("the last sweep: %v", err)
	}
	var state, code, reason string
	if err := env.db.Read().QueryRow(`SELECT state, COALESCE(failure_code, ''), COALESCE(reason, '') FROM jobs WHERE id = ?`, id).
		Scan(&state, &code, &reason); err != nil {
		t.Fatal(err)
	}
	if State(state) != Failed || code != "worker.lease_lost" || reason == "" {
		t.Fatalf("after the third loss = %s code %q reason %q; want failed with worker.lease_lost and a sentence", state, code, reason)
	}
	if outcome, closed, failure := env.attemptOutcomeOf(t, id, job.Attempt); !closed || outcome != "fail" || failure == "" {
		t.Errorf("the third attempt row = %q closed %v (%q); want fail with its reason", outcome, closed, failure)
	}
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil || len(moved) != 0 {
		t.Fatalf("a sweep after the end moved %d, %v; want 0", len(moved), err)
	}
}

// TestARequeueWithAnotherReasonBreaksTheRun: a requeue for some other reason between two lease losses breaks the run of
// losses, so the next loss is the first of a new run and the job goes back to waiting, not to the cap.
func TestARequeueWithAnotherReasonBreaksTheRun(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	const why = "its worker stopped answering"
	for n := 1; n < LeaseLostCap; n++ {
		if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-" + string(rune('0'+n)), LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil {
			t.Fatalf("claim %d = %+v, %v", n, job, err)
		}
		env.clk.advance(2 * time.Minute)
		if _, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil {
			t.Fatalf("loss %d: %v", n, err)
		}
	}
	if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-other", LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil {
		t.Fatalf("the claim before the other requeue = %+v, %v", job, err)
	}
	if err := env.q.Requeue(ctx, id, "another reason"); err != nil {
		t.Fatalf("requeue for another reason: %v", err)
	}
	if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-after", LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil {
		t.Fatalf("the claim after it = %+v, %v", job, err)
	}
	env.clk.advance(2 * time.Minute)
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil || len(moved) != 1 || moved[0].Stopped {
		t.Fatalf("the loss after another reason = %+v, %v; want one requeued loss, not the cap", moved, err)
	}
	if state, _, _ := env.leaseJob(t, id); state != Waiting {
		t.Fatalf("after the loss the job is %s; want waiting", state)
	}
}

// TestARetryAfterTheCapStartsTheCountAgain: a job the cap failed goes back to the count at zero when a person presses
// Retry. Its first losses after the retry are requeued again, and only the third in a row ends it.
func TestARetryAfterTheCapStartsTheCountAgain(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	const why = "its worker stopped answering"
	loseOnce := func(lease string) ExpiredLease {
		if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: lease, LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil {
			t.Fatalf("claim %s = %+v, %v", lease, job, err)
		}
		env.clk.advance(2 * time.Minute)
		moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why)
		if err != nil || len(moved) != 1 {
			t.Fatalf("the loss under %s moved %d, %v; want 1", lease, len(moved), err)
		}
		return moved[0]
	}
	for n := 1; n <= LeaseLostCap; n++ {
		loseOnce("first-" + string(rune('0'+n)))
	}
	if state, _, _ := env.leaseJob(t, id); state != Failed {
		t.Fatalf("after the cap the job is %s; want failed", state)
	}
	if err := env.q.Retry(ctx, id, 0); err != nil {
		t.Fatalf("retry: %v", err)
	}
	for n := 1; n < LeaseLostCap; n++ {
		if e := loseOnce("again-" + string(rune('0'+n))); e.Stopped {
			t.Fatalf("loss %d after the retry was stopped; the count starts again at zero", n)
		}
		if state, _, _ := env.leaseJob(t, id); state != Waiting {
			t.Fatalf("after loss %d after the retry the job is %s; want waiting", n, state)
		}
	}
	if e := loseOnce("again-last"); !e.Stopped {
		t.Fatal("the third loss after the retry was not stopped")
	}
}

// TestALeaseRenewedAfterTheListLeavesTheJobRunning: a lease the sweep listed as lapsed is extended before the cap ends
// the job, by a renew that read its clock before the lease ran out. The cap's finish is fenced on the lapsed lease, so
// the job stays running under its live lease and its attempt stays open.
func TestALeaseRenewedAfterTheListLeavesTheJobRunning(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	const why = "its worker stopped answering"
	for n := 1; n < LeaseLostCap; n++ {
		if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-" + string(rune('0'+n)), LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil {
			t.Fatalf("claim %d = %+v, %v", n, job, err)
		}
		env.clk.advance(2 * time.Minute)
		if _, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil {
			t.Fatalf("loss %d: %v", n, err)
		}
	}
	job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-last", LeaseUntil: env.clk.now().Add(time.Minute)})
	if err != nil || job == nil {
		t.Fatalf("the last claim = %+v, %v", job, err)
	}
	env.clk.advance(2 * time.Minute)
	later := env.clk.now().Add(time.Minute)
	beforeLeaseFail = func(jobID int64) {
		// The late renew: its write lands after the list, and extends the lease the list saw as lapsed.
		if err := env.db.Tx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`, ms(later), jobID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { beforeLeaseFail = nil })
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil || len(moved) != 0 {
		t.Fatalf("the sweep moved %d, %v; want 0: the renewed job is not the sweep's", len(moved), err)
	}
	var state, leaseID string
	if err := env.db.Read().QueryRow(`SELECT state, COALESCE(lease_id, '') FROM jobs WHERE id = ?`, id).Scan(&state, &leaseID); err != nil {
		t.Fatal(err)
	}
	if State(state) != Running || leaseID != "lease-last" {
		t.Fatalf("the renewed job is %s under lease %q; want running under lease-last", state, leaseID)
	}
	if _, closed, _ := env.attemptOutcomeOf(t, id, job.Attempt); closed {
		t.Errorf("the renewed job's attempt was closed; want it open")
	}
}

// TestAStaleSweepCannotFailTheRunThatTookTheJobAfterItRead pins the cap path with the same stale-read interleaving
// TestAStaleSweepCannotRequeueTheJobThatMovedOn uses for the requeue path. One sweep lists attempt 2's lease-2 as
// lapsed; another sweep requeues it and the next claim takes the job under lease-3. The stale sweep then reaches the
// cap and fails the job by the lease it listed. lease-3 has run out by the stale sweep's time too, so only the lease
// fence refuses it: a time-only fence would fail the live attempt 3 under its worker.
func TestAStaleSweepCannotFailTheRunThatTookTheJobAfterItRead(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	const why = "its worker stopped answering"

	// Loss 1: the first attempt's lease runs out and the job goes back.
	if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-1", LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil || job.ID != id {
		t.Fatalf("claim 1 = %+v, %v", job, err)
	}
	env.clk.advance(2 * time.Minute)
	if moved, err := env.q.ExpireLeases(ctx, env.clk.now(), why); err != nil || len(moved) != 1 || moved[0].Stopped {
		t.Fatalf("loss 1 = %+v, %v; want one requeued loss", moved, err)
	}

	// Attempt 2's lease runs out. The stale sweep reads the queue here and lists lease-2 as lapsed.
	if job, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-2", LeaseUntil: env.clk.now().Add(time.Minute)}); err != nil || job == nil || job.Attempt != 2 {
		t.Fatalf("claim 2 = %+v, %v; want attempt 2", job, err)
	}
	env.clk.advance(2 * time.Minute)
	readAt := env.clk.now()
	var listed int
	if err := env.db.Read().QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = ? AND state = ? AND lease_id = ? AND lease_until <= ?`,
		id, string(Running), "lease-2", ms(readAt)).Scan(&listed); err != nil || listed != 1 {
		t.Fatalf("the stale sweep's read listed %d, %v; want lease-2 once", listed, err)
	}

	// The second sweep gets there first: it requeues attempt 2, and the next claim takes the job under lease-3, which
	// runs for a minute from now.
	if moved, err := env.q.ExpireLeases(ctx, readAt, why); err != nil || len(moved) != 1 {
		t.Fatalf("the second sweep moved %d, %v; want 1", len(moved), err)
	}
	lease3Until := env.clk.now().Add(time.Minute)
	live, err := env.q.Claim(ctx, "w1", ClaimOptions{LeaseID: "lease-3", LeaseUntil: lease3Until})
	if err != nil || live == nil || live.ID != id || live.Attempt != 3 {
		t.Fatalf("the live claim = %+v, %v; want job %d attempt 3", live, err, id)
	}

	// The stale sweep's body now runs, as ExpireLeases runs it: count the run, then the cap. Its clock is past lease-3's
	// end, so a fence on time alone would match the live attempt.
	lost, err := env.q.leaseLostRun(ctx, id, why)
	if err != nil {
		t.Fatal(err)
	}
	if lost+1 < LeaseLostCap {
		t.Fatalf("the stale sweep counts %d losses; want the cap of %d so this exercises the cap path", lost+1, LeaseLostCap)
	}
	staleNow := lease3Until.Add(time.Second)
	err = env.q.failLeaseLost(ctx, id, "lease-2", lost+1, staleNow)
	var changed *ErrChangedSince
	if err == nil {
		state := env.stateOf(t, id)
		t.Fatalf("the stale sweep's cap finish landed: the live attempt 3 is closed and the job is %s under lease-3", state)
	}
	if !errors.As(err, &changed) && !errors.Is(err, ErrLeaseGone) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("the stale sweep's cap finish = %v; want a refusal (ErrChangedSince/ErrLeaseGone/ErrNotFound)", err)
	}

	// The job still belongs to lease-3's run: running, attempt 3 open, and the worker's own result lands normally.
	if state := env.stateOf(t, id); state != Running {
		t.Fatalf("after the stale cap finish the job is %s; want still running under lease-3", state)
	}
	if outcome, closed, _ := env.attemptOutcomeOf(t, id, 3); closed || outcome != "" {
		t.Fatalf("the live attempt 3 = %q closed %v; want it left open", outcome, closed)
	}
	if err := env.q.FinishLeased(ctx, id, live.Attempt, "lease-3", Result{Verdict: VerdictDone, Outcome: "smaller"}); err != nil {
		t.Fatalf("the live worker's finish = %v; want it to land", err)
	}
}
