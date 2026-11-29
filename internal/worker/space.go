// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// spaceStatTimeout bounds the gate's free-space reads as a whole: a share can hang, and a claim must not wait on it
// once per library.
const spaceStatTimeout = 5 * time.Second

// spaceFresh is how old the gate's answer may be before the Jobs list stops using it. A slot that has not asked for
// work for longer than this is not being held by a short disk, so the words could name a disk that no longer holds
// anything; the list then says nothing rather than something stale.
const spaceFresh = 30 * time.Second

// Space is the low-space gate (page 11's processing.lowSpaceGB). Before a claim it reads the free space of the data
// folder, where staging lives, and of each library's folder. A short data disk starts no job at all. A library whose
// disk is short takes no job, and its jobs wait, not fail. A read that fails or hangs does not stop work: the health
// check says so instead. The gate logs one line when a disk starts to wait and one when its space is back.
type Space struct {
	// Free reads the free bytes of the volume that holds a path (fsx.FreeBytes in the app).
	Free func(path string) (uint64, error)
	// DataDir is the data folder, read before every claim.
	DataDir  string
	WorkerID string
	// Events receives the wait and back lines. nil records nothing.
	Events Emitter
	// Timeout bounds all of the gate's disk reads together. Zero is spaceStatTimeout.
	Timeout time.Duration

	mu      sync.Mutex
	waiting map[string]bool
	// last is the gate's most recent answer for each disk ("data", "lib:<id>"), so a waiting job's row can
	// say what holds it. Guarded by mu. nil until the first Gate call.
	last map[string]spaceReading
}

// spaceReading is the gate's answer for one disk: whether it is short, how much was free, and when it was read.
type spaceReading struct {
	low  bool
	free uint64
	at   time.Time
}

// WaitingReason is the sentence the Jobs list shows for a waiting job, or "" when no fresh answer says a disk is
// short. The data disk is asked first: while it is short, no job starts anywhere.
func (s *Space) WaitingReason(libraryID int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.last["data"]; ok && r.fresh() && r.low {
		return fsx.WaitReason(fsx.OnDataDisk, r.free)
	}
	if r, ok := s.last["lib:"+strconv.FormatInt(libraryID, 10)]; ok && r.fresh() && r.low {
		return fsx.WaitReason(fsx.OnLibraryDisk, r.free)
	}
	return ""
}

func (r spaceReading) fresh() bool {
	return time.Since(r.at) <= spaceFresh
}

// Gate says which libraries may take a job now. libs is nil when no check could be made (no database to read the
// limit from), which leaves the claim unlimited. An empty non-nil libs means no library may take one. stopAll is true
// when the data disk is short: nothing starts.
func (s *Space) Gate(ctx context.Context, db *store.DB) (libs []int64, stopAll bool) {
	if s.Free == nil {
		return nil, false
	}
	// Every disk read shares one deadline, so with several libraries on a hung share the claim waits the bound once,
	// not once per library. A disk not read in time is unknown, which lets its library take jobs, as a failed read does.
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = spaceStatTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	limit := fsx.LowSpaceDefault
	if db != nil {
		limit = settings.Get(ctx, db, "processing.lowSpaceGB", fsx.LowSpaceDefault)
	}
	if s.DataDir != "" {
		if free, err := s.stat(rctx, s.DataDir); err == nil {
			low := fsx.Low(free, limit)
			s.note(ctx, "data", low, free, "Waiting for space: "+fsx.WaitSentence(fsx.OnDataDisk, free, limit),
				"Space is back on the data disk: jobs start again.")
			if low {
				return []int64{}, true
			}
		}
	}
	if db == nil {
		return nil, false
	}
	rows, err := db.Read().QueryContext(ctx, `SELECT id, name, path FROM libraries WHERE paused = 0`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	libs = []int64{}
	for rows.Next() {
		var id int64
		var name, path string
		if err := rows.Scan(&id, &name, &path); err != nil {
			return nil, false
		}
		key := "lib:" + strconv.FormatInt(id, 10)
		free, err := s.stat(rctx, path)
		if err != nil {
			libs = append(libs, id)
			continue
		}
		low := fsx.Low(free, limit)
		s.libraryNote(ctx, key, name, low, free, limit)
		if !low {
			libs = append(libs, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false
	}
	return libs, false
}

func (s *Space) libraryNote(ctx context.Context, key string, name string, low bool, free uint64, limit int) {
	s.note(ctx, key, low, free,
		"Waiting for space: library "+name+". "+fsx.WaitSentence(fsx.OnLibraryDisk, free, limit),
		"Space is back on library "+name+": its jobs start again.")
}

// note keeps the gate's answer for this disk, so the Jobs list can say what a waiting job waits for, and emits the
// wait line when a disk starts to be short and the back line when it recovers, once each.
func (s *Space) note(ctx context.Context, key string, low bool, free uint64, waitMsg, backMsg string) {
	s.mu.Lock()
	if s.waiting == nil {
		s.waiting = map[string]bool{}
	}
	if s.last == nil {
		s.last = map[string]spaceReading{}
	}
	was := s.waiting[key]
	s.waiting[key] = low
	s.last[key] = spaceReading{low: low, free: free, at: time.Now()}
	s.mu.Unlock()
	if s.Events == nil {
		return
	}
	switch {
	case low && !was:
		_ = s.Events.Emit(events.Event{Kind: events.KindNote, Level: events.LevelWarn, Code: "space.waiting",
			Message: waitMsg, WorkerID: s.WorkerID, Source: "worker"})
	case !low && was:
		_ = s.Events.Emit(events.Event{Kind: events.KindNote, Level: events.LevelInfo, Code: "space.back",
			Message: backMsg, WorkerID: s.WorkerID, Source: "worker"})
	}
}

// stat reads free space under the gate's deadline. A stat that does not answer by then is an error, not a wait.
func (s *Space) stat(ctx context.Context, path string) (uint64, error) {
	type reading struct {
		n   uint64
		err error
	}
	ch := make(chan reading, 1)
	go func() {
		n, err := s.Free(path)
		ch <- reading{n, err}
	}()
	select {
	case r := <-ch:
		return r.n, r.err
	case <-ctx.Done():
		return 0, fmt.Errorf("the free space of %s did not answer: %w", path, ctx.Err())
	}
}
