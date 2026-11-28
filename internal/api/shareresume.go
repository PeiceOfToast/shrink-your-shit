// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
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
	// One look per share, with every library that waits on it: a library whose folder is refused
	// holds the whole share, so a pause a job set sticks until the folder is the one the library
	// watches again (risk 1). Resuming it would clear the pause and let the queue claim the library's
	// jobs, which could only be requeued.
	byShare := map[int64][]library.Library{}
	var order []int64
	for _, lib := range paused {
		if lib.ShareID == nil {
			continue
		}
		id := *lib.ShareID
		if _, ok := byShare[id]; !ok {
			order = append(order, id)
		}
		byShare[id] = append(byShare[id], lib)
	}
	for _, id := range order {
		libs := byShare[id]
		if rs.Shares != nil && rs.Shares.Mode() == share.ModeHelper {
			sh, err := rs.Shares.Reconnect(ctx, id)
			if err != nil || !sh.Connected {
				continue // still not mounted: the libraries keep waiting
			}
		}
		if rs.shareDown(ctx, libs[0].SharePoint) {
			continue // mounted, but its point does not answer: still down
		}
		refused := false
		for _, lib := range libs {
			if !fsx.FolderInsideWithin(ctx, lib.SharePoint, lib.Path, 0) {
				refused = true
				break
			}
		}
		if refused {
			continue // the share answers, but not at the folder this library watches
		}
		s.resumeShare(ctx, id)
	}
}
