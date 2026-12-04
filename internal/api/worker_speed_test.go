// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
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
	why := e.srv.LocalLeave()(context.Background())(big)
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

// A held peer (low disk, a missing tool) takes no job now, so it must not make the slow worker leave one: the control
// leaves the big file while the peer is fine, and takes it once the peer holds back.
func TestHeldPeerDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	if c := claimed(t, claimAs(t, e, slow.Token)); c.Job != nil {
		t.Fatalf("control: the fast peer is fine, yet the slow remote claimed %+v; want the big file left", c.Job)
	}
	e.srv.setHolding(fast.WorkerID, &workerHoldingBackJSON{Code: holdingLowDisk, Message: "Low disk on the worker."})
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("with the fast peer holding back, claim = %+v; want the big job %d", c.Job, bigID)
	}
}

// A fast peer that is allowed on another library only does not hold a job on this one.
func TestUnmappedFastPeerDoesNotHoldAJob(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	other := addTestLibrary(t, e, "Other")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, other)
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, other, "fast")...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("claim = %+v; want the big job %d: the fast peer has no place on this library", c.Job, bigID)
	}
}

// A paused fast peer takes no new file, so it does not hold one back: the control leaves the big file while it runs,
// and the slow worker takes it once the peer is paused.
func TestPausedPeerDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	if c := claimed(t, claimAs(t, e, slow.Token)); c.Job != nil {
		t.Fatalf("control: the fast peer runs, yet the slow remote claimed %+v; want the big file left", c.Job)
	}
	rec := e.do(http.MethodPost, "/api/v2/workers/"+fast.WorkerID+"/pause", `{}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause the fast peer = %d %s", rec.Code, rec.Body)
	}
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("with the fast peer paused, claim = %+v; want the big job %d", c.Job, bigID)
	}
}

// A running remote job's progress reaches the Jobs list: a renew forwards the worker's progress line, and the list's
// progress.etaMs is that line's time left (the number the ui-shop page shows).
func TestRemoteRunningJobShowsItsEta(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	jobID, _ := enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))

	body := claimBody(t, c)
	body["events"] = []map[string]any{{
		"kind": "progress", "message": "",
		"progress": map[string]any{"pct": 42, "speed": 2.5, "etaMs": 900000},
	}}
	if rec := renewAs(t, e, a.Token, body); rec.Code != http.StatusOK {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body)
	}

	e.srv.Jobs(e.queue, library.NewCatalog(e.db), flow.Open(e.db), e.bus, nil)
	rec := e.do(http.MethodGet, "/api/v2/jobs", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("jobs list = %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Items []struct {
			ID       string `json:"id"`
			Progress *struct {
				EtaMs *int64 `json:"etaMs"`
			} `json:"progress"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	want := strconv.FormatInt(jobID, 10)
	for _, it := range page.Items {
		if it.ID != want {
			continue
		}
		if it.Progress == nil || it.Progress.EtaMs == nil || *it.Progress.EtaMs != 900000 {
			t.Fatalf("job %s progress = %+v; want etaMs 900000 from the renew", want, it.Progress)
		}
		return
	}
	t.Fatalf("job %s is not on the list: %s", want, rec.Body)
}

// A fast peer outside its working hours does not hold a job: its own claim would take nothing now.
func TestPeerOutsideItsHoursDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	// Hours that open two hours from now: the fast peer's own claim would give nothing at this clock.
	now := e.clock.Now().UTC()
	hours := map[string]any{"hours": map[string]string{"from": now.Add(2 * time.Hour).Format("15:04"), "to": now.Add(3 * time.Hour).Format("15:04")}}
	if rec := patchWorkerAs(e, cookie, fast.WorkerID, mustJSON(t, hours)); rec.Code != http.StatusOK {
		t.Fatalf("set the fast peer's hours = %d %s", rec.Code, rec.Body)
	}
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("claim = %+v; want the big job %d: the fast peer is outside its hours", c.Job, bigID)
	}
}

// A peer whose presence cannot be read is not counted: the control leaves the big file for it, and the unreadable
// presence takes the peer out of the count.
func TestPeerWithUnreadablePresenceDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	if c := claimed(t, claimAs(t, e, slow.Token)); c.Job != nil {
		t.Fatalf("control: the fast peer is readable, yet the slow remote claimed %+v; want the big file left", c.Job)
	}
	e.exec(t, `UPDATE workers SET last_seen = 'not a time' WHERE id = ?`, fast.WorkerID)
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("with the fast peer's presence unreadable, claim = %+v; want the big job %d", c.Job, bigID)
	}
}

// A peer whose every family failed its test has no place its claim would give, so it does not count as free. Its busy
// estimate is unknown, which keeps it out of the rule. CPU is always a family (workers.Resolve adds it), so it is
// reported failing too.
func TestBusyForIgnoresFailedFamilies(t *testing.T) {
	e := newEnv(t, true)
	e.setup()
	rs := e.srv.ready.Load()
	wk := workers.Worker{ID: "studio", Slots: 1, Report: []hw.FamilyReport{
		{Family: "qsv", Label: "Intel Quick Sync", Status: hw.FamilyFailing, Reason: "the encoder stopped"},
		{Family: "cpu", Label: "CPU (x265)", Status: hw.FamilyFailing, Reason: "the encoder stopped"},
	}}
	// It has a speed and a running job, so a wrongly counted family would report a wait; with every family failing,
	// there is no place to wait for, and the answer is unknown.
	busy, _ := enqueueJob(t, e, addTestLibrary(t, e, "Clips"), "busy.mkv")
	setLength(t, e, "busy.mkv", 180)
	e.exec(t, `UPDATE jobs SET state = 'running', worker_id = 'studio' WHERE id = ?`, busy)
	e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at)
		VALUES (?, 1, 'studio', '', ?)`, busy, e.clock.Now().UnixMilli())
	_, known, err := e.srv.busyFor(context.Background(), rs, wk, 6, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if known {
		t.Fatalf("a worker whose every family failed reads as having a wait; want unknown")
	}
}

// The "Left for" sentence reaches the jobs list: the big file the slow remote left is waiting, and its reason is the
// sentence the claim wrote, naming the peer that would finish it sooner.
func TestLeftForSentenceReachesTheJobsList(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	remoteWorker := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, remoteWorker, lib)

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

	busyID, _ := enqueueJob(t, e, lib, "local-busy.mkv")
	setLength(t, e, "local-busy.mkv", 180)
	e.exec(t, `UPDATE jobs SET state = 'running', worker_id = 'local' WHERE id = ?`, busyID)
	e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at)
		VALUES (?, 1, 'local', '', ?)`, busyID, e.clock.Now().UnixMilli())

	smallID, _ := enqueueJob(t, e, lib, "small.mkv")
	setLength(t, e, "small.mkv", 2)
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)
	if c := claimed(t, claimAs(t, e, remoteWorker.Token)); c.Job == nil || c.Job.ID != strconv.FormatInt(smallID, 10) {
		t.Fatalf("the slow remote's claim = %+v; want the small job %d", c.Job, smallID)
	}

	e.srv.Jobs(e.queue, library.NewCatalog(e.db), flow.Open(e.db), e.bus, nil)
	rec := e.do(http.MethodGet, "/api/v2/jobs", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("jobs list = %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Items []struct {
			ID     string `json:"id"`
			Result *struct {
				Reason *string `json:"reason"`
			} `json:"result"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	want := strconv.FormatInt(bigID, 10)
	sentence := regexp.MustCompile(`^Left for .+: done ~[0-9]+ min sooner$`)
	for _, it := range page.Items {
		if it.ID != want {
			continue
		}
		if it.Result == nil || it.Result.Reason == nil || !sentence.MatchString(*it.Result.Reason) {
			t.Fatalf("big job %s reason = %+v; want a \"Left for …: done ~N min sooner\" sentence", want, it.Result)
		}
		return
	}
	t.Fatalf("big job %s is not on the list: %s", want, rec.Body)
}

// lowSpace is a disk too short for any job on every library: the local worker's own gate answers it.
type lowSpace struct{}

func (lowSpace) WaitingReason(int64) string { return "Not enough free space on the library's disk" }

// A local worker whose disk is too short for the library cannot take the job, so it does not hold it for a faster
// remote's claim: the remote takes the big file the local would otherwise be left to finish.
func TestLocalLowSpaceDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	remoteWorker := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, remoteWorker, lib)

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

	// This computer is busy for 30 minutes, as in the other speed tests, so the small file is kept for the remote.
	busyID, _ := enqueueJob(t, e, lib, "local-busy.mkv")
	setLength(t, e, "local-busy.mkv", 180)
	e.exec(t, `UPDATE jobs SET state = 'running', worker_id = 'local' WHERE id = ?`, busyID)
	e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at)
		VALUES (?, 1, 'local', '', ?)`, busyID, e.clock.Now().UnixMilli())

	smallID, _ := enqueueJob(t, e, lib, "small.mkv")
	setLength(t, e, "small.mkv", 2)
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)

	// Control: the local disk is fine, so the local holds the big file for itself and the remote takes the small one.
	if c := claimed(t, claimAs(t, e, remoteWorker.Token)); c.Job == nil || c.Job.ID != strconv.FormatInt(smallID, 10) {
		t.Fatalf("control claim = %+v; want the small job %d", c.Job, smallID)
	}
	// The remote's one place runs the small file; it is done before the remote asks again.
	e.exec(t, `UPDATE jobs SET state = 'done' WHERE id = ?`, smallID)
	if c := claimed(t, claimAs(t, e, remoteWorker.Token)); c.Job != nil {
		t.Fatalf("control: the local is free, yet the remote took %+v; want the big job %d held for it", c.Job, bigID)
	}

	// The local disk is now too short: the local cannot take the big file, so it is not held.
	e.srv.Jobs(e.queue, library.NewCatalog(e.db), flow.Open(e.db), e.bus, lowSpace{})
	c := claimed(t, claimAs(t, e, remoteWorker.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("with the local disk short, the remote's claim = %+v; want the big job %d", c.Job, bigID)
	}
}

// A paired machine runs one job at a time, so its two working families are still one place. A fast paired peer with
// two OK families is busy with its one job for 180 more minutes: it is not free, and the slow worker takes the 60-min
// file (200 min for it, against the peer's 190 min), instead of leaving it for a "free" peer that is not.
func TestPairedPeerWithTwoFamiliesHasOnePlace(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	mapForClaim(t, e, cookie, fast, lib)
	two := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": "Intel Quick Sync", "device": "/dev/dri/renderD128", "status": "ok",
			"codecs": []map[string]any{{"name": "hevc_qsv", "ok": true}}},
		{"family": "cpu", "label": "CPU (x265)", "status": "ok",
			"codecs": []map[string]any{{"name": "libx265", "ok": true}}},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", two, workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	slots := mustJSON(t, map[string]any{"encoders": []map[string]any{{"family": "qsv", "slots": 1}, {"family": "cpu", "slots": 1}}})
	if rec := patchWorkerAs(e, cookie, fast.WorkerID, slots); rec.Code != http.StatusOK {
		t.Fatalf("save the fast worker's slots = %d %s", rec.Code, rec.Body)
	}
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)

	// The fast peer's one job: 1080 min of media at 6x is 180 min, and it has just started.
	runID, _ := enqueueJob(t, e, lib, "peer-running.mkv")
	setLength(t, e, "peer-running.mkv", 1080)
	e.exec(t, `UPDATE jobs SET state = 'running', worker_id = ? WHERE id = ?`, fast.WorkerID, runID)
	e.exec(t, `INSERT INTO job_attempts (job_id, attempt, worker_id, rung, started_at)
		VALUES (?, 1, ?, '', ?)`, runID, fast.WorkerID, e.clock.Now().UnixMilli())

	bigID, _ := enqueueJob(t, e, lib, "sixty.mkv")
	setLength(t, e, "sixty.mkv", 60)
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("the slow worker's claim = %+v; want the 60-min job %d taken: the fast peer is busy for 180 min", c.Job, bigID)
	}
}

// A fast peer whose folder test for the library has not passed cannot take the library's job, so it does not hold it:
// the slow worker takes the big file (231 min at 6x is 38 min for the peer, which the rule would otherwise leave for it).
func TestPeerWithoutAPassedFolderTestDoesNotHoldJobs(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	slow := pairWorker(t, e, cookie, "Slow PC")
	fast := pairWorker(t, e, cookie, "Fast PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, slow, lib)
	// The fast peer has a working processor with a slot, so its only missing piece is the folder test.
	cpu := mustJSON(t, map[string]any{"encoders": []map[string]any{{"family": "cpu", "label": "CPU (x265)", "status": "ok",
		"codecs": []map[string]any{{"name": "libx265", "ok": true}}}}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", cpu, workerAuth(fast.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("fast worker's hello = %d %s", rec.Code, rec.Body)
	}
	slot := mustJSON(t, map[string]any{"encoders": []map[string]any{{"family": "cpu", "slots": 1}}})
	if rec := patchWorkerAs(e, cookie, fast.WorkerID, slot); rec.Code != http.StatusOK {
		t.Fatalf("save the fast worker's slots = %d %s", rec.Code, rec.Body)
	}
	entries := mustJSON(t, map[string]any{"libraries": []map[string]string{libraryEntry(strconv.FormatInt(lib.ID, 10), lib.Path, "read_write")}})
	if rec := patchWorkerAs(e, cookie, fast.WorkerID, entries); rec.Code != http.StatusOK {
		t.Fatalf("save the fast worker's libraries = %d %s", rec.Code, rec.Body)
	}
	recordRuns(t, e, slow.WorkerID, 0.3, 60, doneHistory(t, e, lib, "slow")...)
	recordRuns(t, e, fast.WorkerID, 6, 60, doneHistory(t, e, lib, "fast")...)
	bigID, _ := enqueueJob(t, e, lib, "big.mkv")
	setLength(t, e, "big.mkv", 231)
	c := claimed(t, claimAs(t, e, slow.Token))
	if c.Job == nil || c.Job.ID != strconv.FormatInt(bigID, 10) {
		t.Fatalf("the slow worker's claim = %+v; want the big job %d: the fast peer's folder test has not passed", c.Job, bigID)
	}
}
