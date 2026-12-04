// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The speed-aware claim (field-test finding 1): before a worker takes a job, it leaves the job for a peer that would finish
// it much sooner. This is the one rule both claim paths call; the peers are the other workers that could take the job
// now or soon.

// leaveForFaster is the claim's Leave rule for worker self: true when some other worker that is online, unpaused,
// allowed on the job's library and has a measured speed would finish the job in under half self's time. A read that
// fails takes the job rather than holding it.
func (s *Server) leaveForFaster(ctx context.Context, rs *Deps, self workers.Worker) func(jobs.Candidate) bool {
	selfSpeed, ok, err := rs.Jobs.Speed(ctx, self.ID)
	if err != nil || !ok {
		return func(jobs.Candidate) bool { return false }
	}
	return func(c jobs.Candidate) bool {
		peers, err := s.peersFor(ctx, rs, self, c.LibraryID)
		if err != nil {
			return false
		}
		return jobs.Leaves(c, selfSpeed, peers)
	}
}

// peersFor is the other workers that could take a job on library now or soon, each with its speed and how long until
// it has a free place. A peer with no speed, no slots or an unknown wait is left out: it cannot be measured, so it
// never holds a job back.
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
		st, err := s.pauseState(ctx, rs, p)
		if err != nil {
			return nil, err
		}
		if st.Paused || st.PausedGlobally || !s.allowedOn(ctx, rs, p, library) {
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
		out = append(out, jobs.Peer{Speed: speed, Until: until})
	}
	return out, nil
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

// busyFor is how long until worker wk has a free place: none when it has one now, else its earliest running job's
// time left at its speed. known is false when neither is true (no slots at all, no speed, or no running estimate).
func (s *Server) busyFor(ctx context.Context, rs *Deps, wk workers.Worker, speed float64, now time.Time) (time.Duration, bool, error) {
	slots := 0
	for _, f := range s.workerFamilies(rs, wk) {
		slots += f.Slots
	}
	running, err := rs.Jobs.RunningAllFor(ctx, wk.ID)
	if err != nil {
		return 0, false, err
	}
	if slots <= 0 {
		return 0, false, nil
	}
	if len(running) < slots {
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
