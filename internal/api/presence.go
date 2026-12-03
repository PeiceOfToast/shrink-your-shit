// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// presenceEvery is how often the app looks at whether a paired machine is still saying hello. It is a
// variable so a test can shorten it. A page reads the same presence when it asks for the workers list.
var presenceEvery = 5 * time.Second

// PresenceLoop sends worker.changed when a paired machine crosses between online and offline
// (live-events-api.md v4): the Workers page then refetches the row. A machine that has not said hello for
// OfflineAfter is offline. The first look records where each machine stands without a frame: the page
// that loaded a moment ago already shows it.
func (s *Server) PresenceLoop(ctx context.Context) {
	t := time.NewTicker(presenceEvery)
	defer t.Stop()
	// offline is where each remote worker stood at the last look. It is the loop's own, so two servers
	// never share it.
	offline := map[string]bool{}
	for {
		s.lookAtPresence(ctx, offline)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// lookAtPresence is one look at every paired machine, sending one frame per crossing since the last.
func (s *Server) lookAtPresence(ctx context.Context, offline map[string]bool) {
	rs := s.ready.Load()
	if rs == nil || rs.Workers == nil {
		return
	}
	list, err := rs.Workers.List(ctx)
	if err != nil {
		return
	}
	for _, wk := range list {
		if wk.Local {
			continue
		}
		down, _, known := s.workerPresence(ctx, rs, wk)
		if !known {
			// A failed read says nothing about the machine: leave it where it last stood, with no frame.
			continue
		}
		was, seen := offline[wk.ID]
		offline[wk.ID] = down
		if !seen || was == down {
			continue
		}
		s.changed(rs, events.KindWorkerChanged, wk.ID)
	}
}
