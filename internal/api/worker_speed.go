// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The speed-aware claim (field-test finding 1): before a worker takes a job, it leaves the job for a peer that would finish
// it much sooner. leaveRule is the one rule every claim path calls: this computer's claim (LocalLeave) and a paired
// machine's claim (the claim handler). A peer counts only when its own claim could take the job now, so the gates
// below are the ones the claim paths apply, not a second list.

// LocalLeave is the built-in worker's leave rule: each claim makes its own rule for this computer.
func (s *Server) LocalLeave() jobs.LeaveFunc {
	return func(ctx context.Context) jobs.Leaver {
		rs := s.ready.Load()
		if rs == nil || rs.Workers == nil {
			return nothingLeft
		}
		self, err := s.workerStore(rs).Get(ctx, workers.LocalID)
		if err != nil {
			return nothingLeft
		}
		return s.leaveRule(ctx, rs, self)
	}
}

// nothingLeft is the rule when none applies: every job is taken.
func nothingLeft(jobs.Candidate) string { return "" }

// leaveRule is one claim's leave rule for worker self. Its own speed is read once; each library's peers are read the
// first time a candidate on that library is asked about, and kept for the rest of the claim.
func (s *Server) leaveRule(ctx context.Context, rs *Deps, self workers.Worker) jobs.Leaver {
	selfSpeed, ok, err := rs.Jobs.Speed(ctx, self.ID)
	if err != nil || !ok {
		return nothingLeft
	}
	peers := map[int64][]jobs.Peer{}
	return func(c jobs.Candidate) string {
		ps, seen := peers[c.LibraryID]
		if !seen {
			// A failed read takes the job rather than holding it on a guess.
			ps, _ = s.peersFor(ctx, rs, self, c.LibraryID)
			peers[c.LibraryID] = ps
		}
		best, saved, ok := jobs.Leave(c, selfSpeed, ps)
		if !ok {
			return ""
		}
		minutes := int64(saved.Round(time.Minute) / time.Minute)
		if minutes < 1 {
			minutes = 1
		}
		return fmt.Sprintf("Left for %s: done ~%d min sooner", best.Name, minutes)
	}
}

// peersFor is the other workers whose own claim could take a job on library now or soon, each with its speed and how
// long until it has a free place. A peer is left out when it is offline or its presence is unknown, holds back, is
// paused or outside its hours (the claim's own gates), has a low-space hold on the library (this computer), is not
// allowed on the library, has no measured speed, or has no place it could claim on.
func (s *Server) peersFor(ctx context.Context, rs *Deps, self workers.Worker, library int64) ([]jobs.Peer, error) {
	list, err := s.workerStore(rs).List(ctx)
	if err != nil {
		return nil, err
	}
	now := rs.now()
	var out []jobs.Peer
	for _, p := range list {
		if p.ID == self.ID {
			continue
		}
		if offline, _, known := s.workerPresence(ctx, rs, p); offline || !known {
			continue
		}
		if s.holdingOf(p.ID) != nil {
			continue
		}
		if !s.workerMayClaim(ctx, rs, p.ID) {
			continue
		}
		st, err := s.pauseState(ctx, rs, p)
		if err != nil {
			return nil, err
		}
		if st.Paused || st.PausedGlobally {
			continue
		}
		if p.Local && s.jobsDeps().waitingReason(library) != "" {
			continue
		}
		if !s.allowedOn(ctx, rs, p, library) {
			continue
		}
		speed, ok, err := rs.Jobs.Speed(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		until, known, err := s.busyFor(ctx, rs, p, speed, now)
		if err != nil {
			return nil, err
		}
		if !known {
			continue
		}
		out = append(out, jobs.Peer{Name: p.Name, Speed: speed, Until: until})
	}
	return out, nil
}

// jobsDeps is the jobs routes' read state, or an empty one before they are wired (no low-space gate to ask).
func (s *Server) jobsDeps() *jobDeps {
	if d := s.jobs.Load(); d != nil {
		return d
	}
	return &jobDeps{}
}

// allowedOn says whether worker p may take a job on library: this computer takes every library, a paired machine the
// ones on its list that passed their folder test.
func (s *Server) allowedOn(ctx context.Context, rs *Deps, p workers.Worker, library int64) bool {
	if p.Local {
		return true
	}
	libs, err := s.remoteStore(rs).Libraries(ctx, p.ID)
	if err != nil {
		return false
	}
	for _, l := range libs {
		if l.LibraryID == library && l.Usable() {
			return true
		}
	}
	return false
}

// busyFor is how long until worker wk could take a job: none when it has a place its claim would give now, else its
// earliest running job's time left at its speed. A place counts only on a family that passed its test (the claim's
// PickFamily gives no others), and only while the worker is under its slots on those families. A paired machine has one
// place in all. known is false when
// no place can come (no working family, no speed, or no running job to estimate from).
func (s *Server) busyFor(ctx context.Context, rs *Deps, wk workers.Worker, speed float64, now time.Time) (time.Duration, bool, error) {
	fams := s.workerFamilies(rs, wk)
	okSlots := 0
	for _, f := range fams {
		if f.Status == hw.FamilyOK {
			okSlots += f.Slots
		}
	}
	if okSlots <= 0 {
		return 0, false, nil
	}
	running, err := rs.Jobs.RunningAllFor(ctx, wk.ID)
	if err != nil {
		return 0, false, err
	}
	rungs, err := rs.Jobs.RunningRungs(ctx, wk.ID)
	if err != nil {
		return 0, false, err
	}
	// A paired machine's client runs one job at a time whatever its families, so it has one place; this computer keeps
	// its real slot count.
	places := okSlots
	if !wk.Local {
		places = 1
	}
	if _, ok := workers.PickFamily(fams, rungs, ""); ok && len(running) < places {
		return 0, true, nil
	}
	if speed <= 0 {
		return 0, false, nil
	}
	left, err := rs.Jobs.RunningRemaining(ctx, wk.ID, speed, now)
	if err != nil {
		return 0, false, err
	}
	if len(left) == 0 {
		return 0, false, nil
	}
	soonest := left[0]
	for _, d := range left[1:] {
		if d < soonest {
			soonest = d
		}
	}
	return soonest, true, nil
}

// fillSpeed sets a worker row's measured speed (x realtime, null before any run) and busyUntil (when it next has a free
// place; null when it has one now or the wait is not known), for the Workers page.
func (s *Server) fillSpeed(ctx context.Context, rs *Deps, wk workers.Worker, row *workerJSON) error {
	speed, ok, err := rs.Jobs.Speed(ctx, wk.ID)
	if err != nil {
		return err
	}
	if ok {
		row.Speed = &speed
	}
	until, known, err := s.busyFor(ctx, rs, wk, speed, rs.now())
	if err != nil {
		return err
	}
	if known && until > 0 {
		at := rs.now().Add(until).UTC().Format(time.RFC3339)
		row.BusyUntil = &at
	}
	return nil
}
