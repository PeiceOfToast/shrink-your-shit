// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

const minute = 60_000 // ms

// The field-test case (finding 1): a slow CPU remote (0.3x) and a fast local QSV worker (6x).

func TestSlowWorkerLeavesTheBigFileForAFastPeer(t *testing.T) {
	big := Candidate{ID: 1, LengthMS: 231 * minute} // 3h51m
	fast := []Peer{{Speed: 6}}
	if !leaves(big, 0.3, fast) {
		t.Fatalf("a 3h51m file at 0.3x (770 min) should be left for a free 6x peer (38.5 min)")
	}
}

func TestSmallFileStaysWithTheSlowWorkerWhenThePeerIsBusy(t *testing.T) {
	small := Candidate{ID: 2, LengthMS: 2 * minute}
	busy := []Peer{{Speed: 6, Until: 30 * time.Minute}}
	if leaves(small, 0.3, busy) {
		t.Fatalf("a 2 min file at 0.3x (6.7 min) should stay when the 6x peer is busy for 30 min")
	}
}

func TestNoHistoryNeverHoldsAJob(t *testing.T) {
	big := Candidate{ID: 1, LengthMS: 231 * minute}
	if leaves(big, 0, []Peer{{Speed: 6}}) {
		t.Fatalf("a worker with no speed must not be held back, and so never holds")
	}
	if leaves(big, 0.3, []Peer{{Speed: 0}}) {
		t.Fatalf("a peer with no speed must never hold a job back")
	}
	if leaves(Candidate{ID: 3, LengthMS: 0}, 0.3, []Peer{{Speed: 6}}) {
		t.Fatalf("a job of unknown length must never be held back")
	}
}

// A claim leaves what the rule says, and takes the next job it may keep; at most LookAhead are left per claim.
func TestClaimLeavesBigJobsAndTakesTheNextOne(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	big := env.enqueue(t, 1, 1)
	small := env.enqueue(t, 2, 1)
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 1`, fmt.Sprintf(`{"durationMs":%d}`, 231*minute))
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 2`, fmt.Sprintf(`{"durationMs":%d}`, 2*minute))

	var asked []int64
	leave := func(c Candidate) string {
		asked = append(asked, c.ID)
		if c.LengthMS > 100*minute {
			return "left"
		}
		return ""
	}
	job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leaverOf(leave)})
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.ID != small {
		t.Fatalf("claim = %+v; want the small job %d after leaving the big job %d (asked %v)", job, small, big, asked)
	}
}

func TestClaimGivesUpAfterLookAhead(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	for f := int64(1); f <= LookAhead+2; f++ {
		env.enqueue(t, f, 1)
		env.exec(t, `UPDATE files SET probe = ? WHERE id = ?`, fmt.Sprintf(`{"durationMs":%d}`, 231*minute), f)
	}
	asked := 0
	job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leaverOf(func(Candidate) string {
		asked++
		return "left"
	})})
	if err != nil {
		t.Fatal(err)
	}
	if job != nil {
		t.Fatalf("claim = %+v; want nothing when every candidate in the look-ahead is left", job)
	}
	if asked != LookAhead {
		t.Fatalf("asked about %d candidates; want exactly LookAhead (%d)", asked, LookAhead)
	}
}

// Speed is the median of the last finished runs: media length over wall time. A failed run says nothing.
func TestSpeedIsTheMedianOfFinishedRuns(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	for f := int64(1); f <= 4; f++ {
		env.enqueue(t, f, 1)
		env.exec(t, `UPDATE files SET probe = ? WHERE id = ?`, fmt.Sprintf(`{"durationMs":%d}`, 60*minute), f)
	}
	base := int64(1_800_000_000_000)
	attempt := func(job int64, wall int64, outcome string) {
		env.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at, finished_at, outcome)
			VALUES (?, 1, 'remote', '', ?, ?, ?)`, job, base, base+wall, outcome)
	}
	attempt(1, 20*minute, "smaller")     // 3x
	attempt(2, 10*minute, "smaller")     // 6x
	attempt(3, 30*minute, "bigger_kept") // 2x
	attempt(4, 1*minute, "failed")       // not a measured run

	speed, ok, err := env.q.Speed(ctx, "remote")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || speed != 3 {
		t.Fatalf("speed = %v ok = %v; want the median 3x", speed, ok)
	}
	if _, ok, _ := env.q.Speed(ctx, "nobody"); ok {
		t.Fatalf("a worker with no finished runs has no speed")
	}
}

// leaves is the rule's yes or no.
func leaves(c Candidate, self float64, peers []Peer) bool {
	_, _, ok := Leave(c, self, peers)
	return ok
}

// A left job shows the sentence until a worker takes it, and the claim that takes it clears it.
func TestLeftReasonIsKeptUntilTheJobIsTaken(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	big := env.enqueue(t, 1, 1)
	small := env.enqueue(t, 2, 1)
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 1`, fmt.Sprintf(`{"durationMs":%d}`, 231*minute))
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 2`, fmt.Sprintf(`{"durationMs":%d}`, 2*minute))

	const sentence = "Left for This computer: done ~25 min sooner"
	job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leaverOf(func(c Candidate) string {
		if c.ID == big {
			return sentence
		}
		return ""
	})})
	if err != nil || job == nil || job.ID != small {
		t.Fatalf("claim = %+v, %v; want the small job", job, err)
	}
	if got := env.q.LeftReason(big); got != sentence {
		t.Fatalf("left reason = %q; want the sentence while the big job waits", got)
	}
	if job, _ := env.q.Claim(ctx, "local", ClaimOptions{Order: OrderOldest}); job == nil || job.ID != big {
		t.Fatalf("the local claim = %+v; want the big job", job)
	}
	if got := env.q.LeftReason(big); got != "" {
		t.Fatalf("left reason = %q after the job was taken; want none", got)
	}
}

// A job left for a faster peer and then cancelled and retried must not show the old reason: the sentence is cleared
// on every move out of waiting, not only when a claim takes the job.
func TestLeftReasonGoesWhenCancelledAndRetried(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 1`, fmt.Sprintf(`{"durationMs":%d}`, 231*minute))

	const sentence = "Left for This computer: done ~25 min sooner"
	leave := func(Candidate) string { return sentence }
	if job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leaverOf(leave)}); err != nil || job != nil {
		t.Fatalf("claim = %+v, %v; want the job left", job, err)
	}
	if got := env.q.LeftReason(id); got != sentence {
		t.Fatalf("left reason = %q; want the sentence while it waits", got)
	}
	if _, err := env.q.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := env.q.Retry(ctx, id, 0); err != nil {
		t.Fatal(err)
	}
	if got := env.q.LeftReason(id); got != "" {
		t.Fatalf("left reason = %q after cancel and retry; want none", got)
	}
}

// Removing a library cancels its waiting jobs in bulk: the sentences go with them.
func TestLeftReasonGoesWhenWaitingIsCancelledInBulk(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	env.exec(t, `UPDATE files SET probe = ? WHERE id = 1`, fmt.Sprintf(`{"durationMs":%d}`, 231*minute))

	leave := func(Candidate) string { return "Left for This computer: done ~25 min sooner" }
	if job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leaverOf(leave)}); err != nil || job != nil {
		t.Fatalf("claim = %+v, %v; want the job left", job, err)
	}
	if err := env.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := env.q.CancelWaitingIn(tx, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := env.q.LeftReason(id); got != "" {
		t.Fatalf("left reason = %q after the library's waiting jobs were cancelled; want none", got)
	}
}

// The half-time boundary: a 60 s job, a peer at 1.5x and self at 1x. The peer finishes in 40 s, which is not under half
// of this worker's 60 s (30 s), so the job is kept. A comparison against the whole time would leave it.
func TestPeerBetweenHalfAndWholeIsKept(t *testing.T) {
	c := Candidate{ID: 1, LengthMS: 60_000}
	if leaves(c, 1, []Peer{{Speed: 1.5}}) {
		t.Fatalf("a peer finishing in 40 s of this worker's 60 s must not take the job")
	}
}

// leaverOf is a fixed leave rule for one claim.
func leaverOf(f func(Candidate) string) LeaveFunc {
	return func(context.Context) Leaver { return f }
}

// Exactly half is kept: a 60 s job, self at 1x (60 s), a peer at 2x (30 s). "Under half" is strict, so a peer finishing
// at exactly half of this worker's time does not take the job.
func TestPeerExactlyHalfIsKept(t *testing.T) {
	c := Candidate{ID: 1, LengthMS: 60_000}
	if leaves(c, 1, []Peer{{Speed: 2}}) {
		t.Fatalf("a peer finishing in exactly half this worker's time must not take the job")
	}
	if !leaves(c, 1, []Peer{{Speed: 2.01}}) {
		t.Fatalf("control: a peer just under half must take the job")
	}
}

// No measured speed for this worker holds nothing: with no history its own time is unknown, so no peer's finish can
// be compared with it, however fast the peer is.
func TestNoHistoryHoldsNothing(t *testing.T) {
	c := Candidate{ID: 1, LengthMS: 60_000}
	fast := []Peer{{Name: "Den PC", Speed: 100, Until: 0}}
	if leaves(c, 0, fast) {
		t.Fatal("a worker with no measured speed left a job for a peer; want every job taken")
	}
}
