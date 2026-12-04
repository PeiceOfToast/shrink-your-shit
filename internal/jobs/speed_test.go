// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"fmt"
	"testing"
	"time"
)

const minute = 60_000 // ms

// The field-test case (finding 1): a slow CPU remote (0.3x) and a fast local QSV worker (6x).

func TestSlowWorkerLeavesTheBigFileForAFastPeer(t *testing.T) {
	big := Candidate{ID: 1, LengthMS: 231 * minute} // 3h51m
	fast := []Peer{{Speed: 6}}
	if !Leaves(big, 0.3, fast) {
		t.Fatalf("a 3h51m file at 0.3x (770 min) should be left for a free 6x peer (38.5 min)")
	}
}

func TestSmallFileStaysWithTheSlowWorkerWhenThePeerIsBusy(t *testing.T) {
	small := Candidate{ID: 2, LengthMS: 2 * minute}
	busy := []Peer{{Speed: 6, Until: 30 * time.Minute}}
	if Leaves(small, 0.3, busy) {
		t.Fatalf("a 2 min file at 0.3x (6.7 min) should stay when the 6x peer is busy for 30 min")
	}
}

func TestNoHistoryNeverHoldsAJob(t *testing.T) {
	big := Candidate{ID: 1, LengthMS: 231 * minute}
	if Leaves(big, 0, []Peer{{Speed: 6}}) {
		t.Fatalf("a worker with no speed must not be held back, and so never holds")
	}
	if Leaves(big, 0.3, []Peer{{Speed: 0}}) {
		t.Fatalf("a peer with no speed must never hold a job back")
	}
	if Leaves(Candidate{ID: 3, LengthMS: 0}, 0.3, []Peer{{Speed: 6}}) {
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
	leave := func(c Candidate) bool {
		asked = append(asked, c.ID)
		return c.LengthMS > 100*minute
	}
	job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: leave})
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
	job, err := env.q.Claim(ctx, "remote", ClaimOptions{Order: OrderOldest, Leave: func(Candidate) bool {
		asked++
		return true
	}})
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
