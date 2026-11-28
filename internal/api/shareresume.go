// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
)

// shareResumeEvery is how often the app looks again at a share whose libraries wait for it. It is a
// variable so a test can shorten it; the person's Try again does the same work at once.
var shareResumeEvery = time.Minute

// ResumeSharesLoop looks again at the shares whose libraries are paused, until ctx ends (S3-7 §5).
// In helper mode it asks for a mount first — the helper leaves a live mount alone and makes a
// dropped one again — then the point itself must answer, bounded, and only then is the pause
// cleared and each library the person has not paused scanned again. A share that still will not
// mount, or whose point still does not answer, keeps its libraries waiting and its drop time.
func (s *Server) ResumeSharesLoop(ctx context.Context) {
	t := time.NewTicker(shareResumeEvery)
	defer t.Stop()
	for {
		s.resumePausedShares(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// resumePausedShares is one look: it asks the helper to mount each share that has a waiting
// library, then asks the point, and resumes the share whose point answers.
func (s *Server) resumePausedShares(ctx context.Context) {
	rs := s.ready.Load()
	if rs == nil || rs.Catalog == nil {
		return
	}
	paused, err := rs.Catalog.SharePausedLibraries(ctx)
	if err != nil {
		if ctx.Err() == nil && rs.Events != nil {
			_ = rs.Events.Emit(events.Event{
				Level: events.LevelWarn, Kind: events.KindWarning, Source: "library",
				Code:    "share.probe_failed",
				Message: "The libraries waiting for a share could not be read: " + err.Error(),
			})
		}
		return
	}
	tried := map[int64]bool{}
	for _, lib := range paused {
		if lib.ShareID == nil || tried[*lib.ShareID] {
			continue
		}
		id := *lib.ShareID
		tried[id] = true
		if rs.Shares != nil && rs.Shares.Mode() == share.ModeHelper {
			sh, err := rs.Shares.Reconnect(ctx, id)
			if err != nil || !sh.Connected {
				continue // still not mounted: the libraries keep waiting
			}
		}
		if rs.shareDown(ctx, lib.SharePoint) {
			continue // mounted, but its point does not answer: still down
		}
		s.resumeShare(ctx, id)
	}
}
