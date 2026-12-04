// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

// recordRuns gives worker a finished run for each of jobIDs: a file of the given length, encoded at speed x realtime
// (the wall time is the length over the speed), so its measured speed is that speed.
func recordRuns(t *testing.T, e *env, workerID string, speed float64, lengthMin int64, jobIDs ...int64) {
	t.Helper()
	length := time.Duration(lengthMin) * time.Minute
	wall := time.Duration(float64(length) / speed)
	for _, id := range jobIDs {
		started := e.clock.Now().UnixMilli()
		e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at, finished_at, outcome)
			VALUES (?, 1, ?, '', ?, ?, 'smaller')`, id, workerID, started, started+wall.Milliseconds())
	}
}

// setLength gives a job's file a probe of the given length, as the library's scan records it.
func setLength(t *testing.T, e *env, name string, lengthMin int64) {
	t.Helper()
	e.exec(t, `UPDATE files SET probe = ? WHERE rel_path = ?`,
		fmt.Sprintf(`{"durationMs":%d}`, time.Duration(lengthMin)*time.Minute/time.Millisecond), name)
}

// The field-test case (finding 1): a slow CPU remote (0.3x) with two big files and a small one, and this computer, a fast
// worker (6x) with a free place. The remote leaves the big file for this computer and takes the small one.
func TestSlowRemoteLeavesTheBigFileForTheFastWorker(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	remoteWorker := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, remoteWorker, lib)

	// History: each worker's last finished runs set its speed. Each run is its own job's attempt.
	var remoteHistory, localHistory []int64
	for i := range 3 {
		name := "remote-history" + strconv.Itoa(i) + ".mkv"
		id, _ := enqueueJob(t, e, lib, name)
		setLength(t, e, name, 60)
		remoteHistory = append(remoteHistory, id)
		name = "local-history" + strconv.Itoa(i) + ".mkv"
		id, _ = enqueueJob(t, e, lib, name)
		setLength(t, e, name, 60)
		localHistory = append(localHistory, id)
	}
	recordRuns(t, e, remoteWorker.WorkerID, 0.3, 60, remoteHistory...)
	recordRuns(t, e, "local", 6, 60, localHistory...)

	// This computer is busy: its one place runs a 3h file at 6x, so it has 30 minutes left. A small file is then
	// not worth leaving for it (6.7 min here against 30 min of waiting), while a big one still is.
	busyID, _ := enqueueJob(t, e, lib, "local-busy.mkv")
	setLength(t, e, "local-busy.mkv", 180)
	e.exec(t, `UPDATE jobs SET state = 'running', worker_id = 'local' WHERE id = ?`, busyID)
	e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at)
		VALUES (?, 1, 'local', '', ?)`, busyID, e.clock.Now().UnixMilli())

	// The queue, newest first: big, then small. The remote's first candidate is the big file.
	smallID, _ := enqueueJob(t, e, lib, "small.mkv")
	setLength(t, e, "small.mkv", 2)
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	c := claimed(t, claimAs(t, e, remoteWorker.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(smallID, 10) {
		t.Fatalf("the slow remote's claim = %+v; want the small job %d, with the big job %d left for this computer", c.Job, smallID, bigID)
	}
	if state, _, _, _ := jobLease(t, e, bigID); state != "waiting" {
		t.Fatalf("the big job is %s; want it waiting for the fast worker", state)
	}
}

// No history is no hold: a remote with no measured runs takes the big file it is offered.
func TestNoHistoryTakesTheBigFile(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	remoteWorker := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, remoteWorker, lib)

	history, _ := enqueueJob(t, e, lib, "history.mkv")
	setLength(t, e, "history.mkv", 60)
	recordRuns(t, e, "local", 6, 60, history)

	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	c := claimed(t, claimAs(t, e, remoteWorker.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("claim = %+v; want the big job %d, since the remote has no measured speed", c.Job, bigID)
	}
}
