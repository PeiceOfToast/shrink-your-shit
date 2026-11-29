// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"database/sql"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// freeMap answers free space per folder; a folder not in the map is an error.
type freeMap struct {
	mu   sync.Mutex
	free map[string]uint64
}

func (f *freeMap) set(path string, n uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.free[path] = n
}

func (f *freeMap) read(path string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.free[path]
	if !ok {
		return 0, context.Canceled
	}
	return n, nil
}

func setLowSpaceGB(t *testing.T, s storedJob, gb int) {
	t.Helper()
	if err := s.db.Tx(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO app_settings (key, value) VALUES ('processing.lowSpaceGB', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, []byte(strconv.Itoa(gb)))
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestAJobWaitsBelowTheLimitAndStartsAboveIt: a library whose disk is short takes no job. The job stays waiting, its
// attempt is not counted, the limit in settings is the one that decides, and the wait and the back are each logged once.
func TestAJobWaitsBelowTheLimitAndStartsAboveIt(t *testing.T) {
	const mtime = int64(1_700_000_000_000_000_000)
	s := newStoredJob(t, mtime)
	dataDir := t.TempDir()
	free := &freeMap{free: map[string]uint64{s.root: 4 << 30, dataDir: 100 << 30}}
	rec := &recorder{}
	b := Builtin{Queue: s.q, DB: s.db, Flows: s.flows, Space: &Space{
		Free: free.read, DataDir: dataDir, WorkerID: "local", Events: rec,
	}}
	before, err := s.q.Get(s.ctx, s.jobID)
	if err != nil {
		t.Fatal(err)
	}

	// 4 GB free, the default limit of 10 GB: nothing is claimed, twice, and the wait is logged once.
	for i := 0; i < 2; i++ {
		w, err := b.Claim(s.ctx, "local")
		if err != nil {
			t.Fatal(err)
		}
		if w != nil {
			t.Fatalf("claim %d took job %d on a short disk; it must wait", i, w.Job.ID)
		}
	}
	waiting, err := s.q.Get(s.ctx, s.jobID)
	if err != nil {
		t.Fatal(err)
	}
	if waiting.State != jobs.Waiting || waiting.Attempt != before.Attempt {
		t.Errorf("job after a wait = %s attempt %d, want waiting at attempt %d: a wait is not a try or a failure",
			waiting.State, waiting.Attempt, before.Attempt)
	}
	if n := countCode(rec, "space.waiting"); n != 1 {
		t.Errorf("space.waiting logged %d times, want once", n)
	}
	// The wait line names the disk in the health check's words (fsx.OnLibraryDisk), so the page and the log agree.
	for _, e := range rec.all() {
		if e.Code == "space.waiting" && !strings.Contains(e.Message, "free "+fsx.OnLibraryDisk+";") {
			t.Errorf("space.waiting message = %q, want it to name the disk as %q", e.Message, fsx.OnLibraryDisk)
		}
	}

	// The limit is the setting: 3 GB lets 4 GB start the job.
	setLowSpaceGB(t, s, 3)
	w, err := b.Claim(s.ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if w == nil || w.Job.ID != s.jobID {
		t.Fatalf("claim with the limit at 3 GB = %+v, want job %d", w, s.jobID)
	}
	if n := countCode(rec, "space.back"); n != 1 {
		t.Errorf("space.back logged %d times, want once", n)
	}
}

// TestTheDataDiskBeingShortStartsNoJob: staging lives on the data disk, so a short data disk holds every job back,
// whatever the libraries have.
func TestTheDataDiskBeingShortStartsNoJob(t *testing.T) {
	const mtime = int64(1_700_000_000_000_000_000)
	s := newStoredJob(t, mtime)
	dataDir := t.TempDir()
	free := &freeMap{free: map[string]uint64{s.root: 100 << 30, dataDir: 2 << 30}}
	b := Builtin{Queue: s.q, DB: s.db, Flows: s.flows, Space: &Space{Free: free.read, DataDir: dataDir, WorkerID: "local"}}
	w, err := b.Claim(s.ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if w != nil {
		t.Fatalf("claim took job %d while the data disk is short", w.Job.ID)
	}
	j, err := s.q.Get(s.ctx, s.jobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.State != jobs.Waiting {
		t.Errorf("state = %s, want waiting", j.State)
	}
}

// TestAStatThatFailsDoesNotStopWork: a read that fails is not a short disk. The health check reports it, and the job
// starts.
func TestAStatThatFailsDoesNotStopWork(t *testing.T) {
	const mtime = int64(1_700_000_000_000_000_000)
	s := newStoredJob(t, mtime)
	free := &freeMap{free: map[string]uint64{}}
	b := Builtin{Queue: s.q, DB: s.db, Flows: s.flows, Space: &Space{Free: free.read, DataDir: t.TempDir(), WorkerID: "local"}}
	w, err := b.Claim(s.ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	if w == nil {
		t.Fatal("a failed space read stopped the job; it must not")
	}
}

// hangFree never answers until the test ends: a share that hangs.
type hangFree struct{ done chan struct{} }

func (h *hangFree) read(string) (uint64, error) {
	<-h.done
	return 0, context.Canceled
}

// TestTheGateWaitsOneBoundForAllItsDisks: with several libraries on shares that never answer, the claim waits the
// bound once, not once per disk, and the disks it could not read count as unknown, so the job starts.
func TestTheGateWaitsOneBoundForAllItsDisks(t *testing.T) {
	const mtime = int64(1_700_000_000_000_000_000)
	s := newStoredJob(t, mtime)
	if err := s.db.Tx(s.ctx, func(tx *sql.Tx) error {
		for i := int64(2); i <= 6; i++ {
			if _, err := tx.Exec(`INSERT INTO libraries (id, name, path, paused) VALUES (?, ?, ?, 0)`,
				i, "lib"+strconv.FormatInt(i, 10), "/lib/"+strconv.FormatInt(i, 10)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	hang := &hangFree{done: make(chan struct{})}
	t.Cleanup(func() { close(hang.done) })

	// Six libraries and the data folder at one bound each: read one after another, this would wait seven times.
	const bound = 100 * time.Millisecond
	b := Builtin{Queue: s.q, DB: s.db, Flows: s.flows, Space: &Space{
		Free: hang.read, DataDir: t.TempDir(), WorkerID: "local", Timeout: bound,
	}}
	start := time.Now()
	w, err := b.Claim(s.ctx, "local")
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if took > 4*bound {
		t.Errorf("claim took %s with hanging disks at a %s bound; want about one bound (7 one by one = %s)",
			took, bound, 7*bound)
	}
	if w == nil {
		t.Fatal("hanging disk reads stopped the job; a disk not read in time must count as unknown")
	}
}

func countCode(rec *recorder, code string) int {
	n := 0
	for _, e := range rec.all() {
		if e.Code == code {
			n++
		}
	}
	return n
}

// TestWaitingReasonForgetsAStaleReading: the Jobs list uses the gate's answer only while it is fresh. A reading older
// than spaceFresh may name a disk that holds nothing any more (no slot has asked since), so it says nothing rather
// than something stale (#983 review).
func TestWaitingReasonForgetsAStaleReading(t *testing.T) {
	s := &Space{}
	s.last = map[string]spaceReading{
		"data":  {low: true, free: 6 << 30, at: time.Now()},
		"lib:7": {low: true, free: 8 << 30, at: time.Now()},
	}
	if got := s.WaitingReason(7); got == "" {
		t.Fatal("a fresh short data disk gave no reason")
	}
	old := time.Now().Add(-spaceFresh - time.Second)
	s.last["data"] = spaceReading{low: true, free: 6 << 30, at: old}
	if got, want := s.WaitingReason(7), fsx.WaitReason(fsx.OnLibraryDisk, 8<<30); got != want {
		t.Fatalf("with a stale data reading, reason = %q; want the fresh library one %q", got, want)
	}
	s.last["lib:7"] = spaceReading{low: true, free: 8 << 30, at: old}
	if got := s.WaitingReason(7); got != "" {
		t.Fatalf("with only stale readings, reason = %q; want none", got)
	}
}
