// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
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

// A peer that goes offline stops holding jobs at once: while it is online the slow remote leaves the big file for it,
// and once its hello is older than OfflineAfter it no longer counts.
func TestOfflinePeerStopsHoldingJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)

	slowHistory := doneHistory(t, e, lib, "slow")
	fastHistory := doneHistory(t, e, lib, "fast")
	recordRuns(t, e, slow.WorkerID, 0.3, 60, slowHistory...)
	recordRuns(t, e, fast.WorkerID, 6, 60, fastHistory...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}

	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	if c := claimed(t, claimAs(t, e, slow.Token)); c.Job != nil {
		t.Fatalf("while the fast peer is online the slow remote claimed %+v; want the big file left", c.Job)
	}
	e.clock.Advance(remote.OfflineAfter + time.Second)
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("after the fast peer went offline, claim = %+v; want the big job %d", c.Job, bigID)
	}
}

// This computer's own claim uses the same rule: a slow local worker leaves a big file for a faster paired machine, and
// the reason it gives names that machine.
func TestLocalWorkerLeavesForAFasterRemote(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, fast, lib)

	slowHistory := doneHistory(t, e, lib, "slow")
	fastHistory := doneHistory(t, e, lib, "fast")
	recordRuns(t, e, "local", 0.3, 60, slowHistory...)
	recordRuns(t, e, fast.WorkerID, 6, 60, fastHistory...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}

	enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)
	var big jobs.Candidate
	if err := e.db.Read().QueryRow(`SELECT j.id, j.library_id FROM jobs j WHERE j.state = 'waiting' ORDER BY j.id DESC LIMIT 1`).Scan(&big.ID, &big.LibraryID); err != nil {
		t.Fatal(err)
	}
	big.LengthMS = 231 * 60_000
	why := e.srv.LocalLeave()(context.Background(), big)
	if !strings.HasPrefix(why, "Left for Worker-001: done ~") {
		t.Fatalf("local leave = %q; want the sentence naming the faster machine", why)
	}
}

// doneHistory is three finished 60-minute jobs for one worker's measured speed. They are done, so they are not
// candidates for a claim, and each is the worker's own attempt (a job takes one attempt per number).
func doneHistory(t *testing.T, e *env, lib library.Library, who string) []int64 {
	t.Helper()
	var ids []int64
	for i := range 3 {
		name := who + "-history" + strconv.Itoa(i) + ".mkv"
		id, _ := enqueueJob(t, e, lib, name)
		setLength(t, e, name, 60)
		e.exec(t, `UPDATE jobs SET state = 'done' WHERE id = ?`, id)
		ids = append(ids, id)
	}
	return ids
}
