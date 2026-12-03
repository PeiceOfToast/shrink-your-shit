// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import "github.com/PeiceOfToast/shrink-your-shit/internal/events"

// changed sends one live changed frame after the write that caused it has committed (live-events-api.md v4): the page
// that shows the thing refetches it. A nil Deps or bus sends nothing; the bus coalesces frames per (kind, id), so a
// handler may send one per thing it changed without flooding a page.
func (s *Server) changed(rs *Deps, kind events.Kind, id string) {
	if rs == nil || rs.Events == nil {
		return
	}
	rs.Events.Changed(kind, id)
}
