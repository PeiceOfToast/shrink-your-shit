// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// logStream is GET /api/v2/log/stream?after=<seq>: every app log line as it is written, in the same object
// GET /api/v2/log lists (live-events-api.md v3). A Last-Event-ID, or ?after=, replays the stored lines after that
// row first, then the stream goes live; without either it starts at the newest stored line. detail=1 includes debug
// lines, exactly as the list does. A ping every 15 s keeps a quiet log connected. It is apart from /api/v2/events so
// a busy log never slows the pages.
func (s *Server) logStream(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil || rs.Events == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		internalError(w)
		return
	}
	q := r.URL.Query()
	detail := q.Get("detail")
	if detail != "" && detail != "0" && detail != "1" {
		writeError(w, http.StatusBadRequest, "invalid_setting", "Use detail=1 to show debug lines, or leave it out.", "detail", 0)
		return
	}
	// The stream carries the whole log (the page filters what it gets); only the level rule follows the list.
	f := events.Filter{AppOnly: true}
	if detail != "1" {
		f.MinLevel = events.LevelInfo
	}
	ctx := r.Context()
	// Last-Event-ID is what the browser sends when it reconnects; ?after= is for a first ask from a known seq.
	lastID := r.Header.Get("Last-Event-ID")
	if lastID == "" {
		lastID = q.Get("after")
	}
	if lastID != "" {
		if n, err := strconv.ParseInt(lastID, 10, 64); err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_setting", "Use the seq of the newest line you saw.", "after", 0)
			return
		}
	}
	cursor, err := resumeCursor(ctx, rs.Events, f, lastID)
	if err != nil {
		internalError(w)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// As on /api/v2/events, the subscription is only a wake-up: what a client gets always comes from the table, so
	// the replay and the live path are one, and an id is always the stored row's.
	wake, unsub := rs.Events.Subscribe(f)
	defer unsub()
	ping := time.NewTicker(s.pingInterval())
	defer ping.Stop()
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()

	for {
		next, err := catchUp(ctx, rs.Events, f, cursor, func(e events.Event) error {
			data, err := json.Marshal(lineOf(e))
			if err != nil {
				return err
			}
			return streamFrame(w, strconv.FormatInt(e.RowID, 10), "log", data)
		})
		if err != nil {
			return // a failed write or read ends the stream; the page reconnects and resumes
		}
		cursor = next
		flusher.Flush()

		select {
		case <-ctx.Done():
			return
		case <-s.stopped:
			return
		case _, open := <-wake:
			// A wake only says something was written; the next pass reads it from the table.
			if !open {
				return
			}
		case <-poll.C:
		case <-ping.C:
			if err := streamFrame(w, "", "ping", []byte("{}")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
