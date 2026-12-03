// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// maxJobLog bounds one job's log read. A job's events are few; the cap keeps a runaway job from filling memory.
const maxJobLog = 20000

// logEventJSON is one line of the job log as types.ts shapes LogEvent.
type logEventJSON struct {
	Seq       int64   `json:"seq"`
	TS        string  `json:"ts"`
	Level     string  `json:"level"`
	Kind      string  `json:"kind"`
	Source    string  `json:"source"`
	Message   string  `json:"message"`
	JobID     *string `json:"jobId"`
	LibraryID *string `json:"libraryId"`
	WorkerID  *string `json:"workerId"`
	// StepIndex is the step the line belongs to (1-based, the same numbering as JobStep.index), so
	// the page groups a run's lines by the step that wrote them. Absent on job-level lines.
	StepIndex  int     `json:"stepIndex,omitempty"`
	NextAction *string `json:"nextAction,omitempty"`
}

// historyJSON is one line of the Summary's history (types.ts HistoryLine).
type historyJSON struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// historyKinds are the lifecycle lines a job's history shows, in the order they happen.
var historyKinds = map[events.Kind]bool{
	events.KindQueued: true, events.KindPicked: true, events.KindRetry: true, events.KindRequeued: true,
	events.KindCancelled: true, events.KindRunStart: true, events.KindRunEnd: true,
	events.KindWarning: true, events.KindError: true,
	events.KindDone: true, events.KindSkipped: true, events.KindFailed: true,
	events.KindRestored: true,
}

// jobEvents reads a job's events, oldest first, one page at a time. attempt 0 is every attempt; a
// positive attempt keeps only that run's events, so a retried job's log does not show the earlier one.
func (s *Server) jobEvents(ctx context.Context, d *jobDeps, id int64, attempt int) ([]events.Event, error) {
	var all []events.Event
	page := events.Page{Limit: 500}
	for {
		evs, next, err := d.bus.Query(ctx, events.Filter{JobID: id, Attempt: attempt}, page)
		if err != nil {
			return nil, err
		}
		all = append(all, evs...)
		if len(evs) < page.Limit || len(all) >= maxJobLog {
			return all, nil
		}
		page.Cursor = next.Cursor
	}
}

// jobExists answers 404 for an id the queue doesn't have. It returns false after writing the answer.
func (s *Server) jobExists(w http.ResponseWriter, r *http.Request, d *jobDeps, id int64) bool {
	_, err := d.queue.Get(r.Context(), id)
	if errors.Is(err, jobs.ErrNotFound) {
		writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
		return false
	}
	if err != nil {
		internalError(w)
		return false
	}
	return true
}

// jobLog is GET /jobs/{id}/events: the job's log, oldest first. ?attempt=N keeps that attempt's run
// events only; without it the log is every attempt's, as it always was.
func (s *Server) jobLog(w http.ResponseWriter, r *http.Request) {
	d := s.jobs.Load()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	id, ok := parseJobID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
		return
	}
	if !s.jobExists(w, r, d, id) {
		return
	}
	attempt := 0
	if v := r.URL.Query().Get("attempt"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "The attempt must be a positive number.", "attempt", 0)
			return
		}
		attempt = n
	}
	evs, err := s.jobEvents(r.Context(), d, id, attempt)
	if err != nil {
		internalError(w)
		return
	}
	// The job's failed line is the History's copy of the run's own end (#1005), but only when the run
	// wrote one. A failure outside a run (a build error, an internal error) has no other line that says
	// what happened, so its failed line stays in the log.
	runEnded := map[int]bool{}
	for _, e := range evs {
		if e.Kind == events.KindRunEnd {
			runEnded[e.Attempt] = true
		}
	}
	out := make([]logEventJSON, 0, len(evs))
	for _, e := range evs {
		if e.Kind == events.KindFailed && runEnded[e.Attempt] {
			continue
		}
		out = append(out, logLine(e))
	}
	writeJSON(w, http.StatusOK, out)
}

// jobHistory is GET /jobs/{id}/history: the job's lifecycle lines, oldest first. Debug lines and lines
// with no text are left out — a run end emptied to keep the reason said once would be a blank row.
func (s *Server) jobHistory(w http.ResponseWriter, r *http.Request) {
	d := s.jobs.Load()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	id, ok := parseJobID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
		return
	}
	if !s.jobExists(w, r, d, id) {
		return
	}
	evs, err := s.jobEvents(r.Context(), d, id, 0)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, historyFrom(evs))
}

// historyFrom builds the lifecycle lines a job's History shows, oldest first: the historyKinds events,
// without debug lines or lines that say nothing — a run end emptied to keep the reason said once would
// otherwise be a blank row. Both the history route and the detail page's history read this.
func historyFrom(evs []events.Event) []historyJSON {
	out := []historyJSON{}
	for _, e := range evs {
		if !historyKinds[e.Kind] || e.Level == events.LevelDebug || e.Message == "" {
			continue
		}
		out = append(out, historyJSON{Time: timeJSON2(e.TS), Level: string(e.Level), Text: e.Message})
	}
	return out
}

// logKind is the log kind a stored event shows as. The outcome kinds have no place in types.ts LogKind, so a
// finished job's line shows as a note, and a failed one as an error.
func logKind(k events.Kind) string {
	switch k {
	case events.KindRestored:
		return string(events.KindNote)
	case events.KindDone, events.KindSkipped:
		return string(events.KindNote)
	case events.KindFailed:
		return string(events.KindError)
	}
	return string(k)
}

// logLine is one stored event as the job log and the stream send it.
func logLine(e events.Event) logEventJSON {
	return logEventJSON{
		Seq: e.Seq, TS: timeJSON2(e.TS), Level: string(e.Level), Kind: logKind(e.Kind), Source: e.Source,
		Message: e.Message, JobID: idOrNil(e.JobID), LibraryID: strOrNil(e.LibraryID), WorkerID: strOrNil(e.WorkerID),
		StepIndex: e.StepIndex, NextAction: strOrNil(e.NextAction),
	}
}

// timeJSON2 is an event's time as RFC 3339 UTC with milliseconds.
func timeJSON2(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
