// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// jobDeps is what the job routes read: the queue, the lookups that name a job's library and workflow, the event
// store for a job's step and warnings, and the low-space gate for why a waiting job has not started. Set with Jobs
// before the server takes requests.
type jobDeps struct {
	queue     *jobs.Queue
	libraries *library.Catalog
	flows     *flow.Store
	bus       *events.Bus
	space     SpaceAnswer
}

// SpaceAnswer is the low-space gate as the Jobs list reads it: the sentence for a waiting job whose disk is too
// short, or "" when nothing holds it. *worker.Space has this shape.
type SpaceAnswer interface {
	WaitingReason(libraryID int64) string
}

// Jobs gives the job routes what they read. space may be nil, which gives the list no low-space reason. Call it
// before Ready.
func (s *Server) Jobs(q *jobs.Queue, libs *library.Catalog, flows *flow.Store, bus *events.Bus, space SpaceAnswer) {
	s.jobs.Store(&jobDeps{queue: q, libraries: libs, flows: flows, bus: bus, space: space})
}

// waitingReason asks the low-space gate, if this server has one, what is holding a waiting job's library.
func (d *jobDeps) waitingReason(libraryID int64) string {
	if d.space == nil {
		return ""
	}
	return d.space.WaitingReason(libraryID)
}

// The five list states the page shows, mapped to the queue's shown filter ("" is every job).
var shownFilter = map[string]string{
	"all": "", "waiting": "waiting", "running": "running", "done": "done", "failed": "failed", "skipped": "skipped",
}

// jobJSON is a job as types.ts shapes it (the list item and the head of the detail).
// putBackJSON is a job whose swap was put back: the original is in place again and the converted copy is gone. At is
// when the copy left (RFC 3339), or the job's finish time when the journal has no time for it.
type putBackJSON struct {
	At string `json:"at"`
}

type jobJSON struct {
	ID       string       `json:"id"`
	State    string       `json:"state"`
	File     string       `json:"file"`
	Library  string       `json:"library"`
	Workflow string       `json:"workflow"`
	Worker   string       `json:"worker"`
	Step     *stepRefJSON `json:"step"`
	// Progress and Encoder are a running job's latest numbers and the encoder it chose. Both are null for a job
	// that is not running, and for a running job until its first progress line.
	Progress   *progressJSON `json:"progress"`
	Encoder    *string       `json:"encoder"`
	QueuedAt   *string       `json:"queuedAt"`
	StartedAt  *string       `json:"startedAt"`
	FinishedAt *string       `json:"finishedAt"`
	TookMs     *int64        `json:"tookMs"`
	Result     resultJSON    `json:"result"`
	// PutBack is null unless the job's swap was put back (its state stays done; the UI shows its sizes as undone).
	PutBack *putBackJSON `json:"putBack"`
}

type stepRefJSON struct {
	Index int    `json:"index"`
	Count int    `json:"count"`
	Name  string `json:"name"`
}

type resultJSON struct {
	SizeBefore int64   `json:"sizeBefore"`
	SizeAfter  *int64  `json:"sizeAfter"`
	Outcome    *string `json:"outcome"`
	FailedStep *string `json:"failedStep"`
	Reason     *string `json:"reason"`
	Warnings   int     `json:"warnings"`
	// OriginalLeftInPlace is true for a done smaller or bigger_replaced job that did not replace its original (a
	// next-to or folder save): the original is still on disk, so the job freed nothing.
	OriginalLeftInPlace bool `json:"originalLeftInPlace"`
}

// jobsPageJSON is GET /jobs: the counts for the five states and one page of items.
type jobsPageJSON struct {
	Counts countsJSON `json:"counts"`
	Items  []jobJSON  `json:"items"`
	Next   *string    `json:"next"`
}

type countsJSON struct {
	All     int `json:"all"`
	Waiting int `json:"waiting"`
	Running int `json:"running"`
	Failed  int `json:"failed"`
	Done    int `json:"done"`
	Skipped int `json:"skipped"`
}

// jobState is the shown state for an inside state: retry_wait shows as waiting.
func jobState(s jobs.State) string {
	if s == jobs.RetryWait {
		return string(jobs.Waiting)
	}
	return string(s)
}

// originalLeftInPlace is a done job with a saving outcome whose original was not replaced. A job put back says so in
// putBack instead.
func originalLeftInPlace(j jobs.Job) bool {
	o := outcomeOf(j)
	return j.State == jobs.Done && (o == "smaller" || o == "bigger_replaced") && !j.Replaced && !j.PutBack
}

// outcomeOf is result.outcome, the contract's values (types.ts JobResult): "smaller", "bigger_kept" or
// "bigger_replaced" for a done job, "skipped" or "failed" for one that ended so, and null otherwise. The stored outcome is a flow code
// only on rows the older remote path wrote; those map here, so the page never sees a flow code. A job with no
// stored outcome is named by its state, which is how the page shows the reason sentence beside it (page 02's
// Result column).
func outcomeOf(j jobs.Job) string {
	switch j.Outcome {
	case "smaller", "bigger_kept", "bigger_replaced":
		return j.Outcome
	case "skip":
		return "skipped"
	case "fatal", "may_pass":
		return "failed"
	case "cancelled", "requeue":
		return ""
	}
	switch j.State {
	case jobs.Skipped:
		return "skipped"
	case jobs.Failed:
		return "failed"
	}
	return ""
}

// view builds one job as the page shows it. The library and workflow names, the latest step, and the warning count
// come from their own packages; a name that can't be read is left empty rather than failing the page.
func (s *Server) view(ctx context.Context, d *jobDeps, j jobs.Job) jobJSON {
	v := jobJSON{
		ID: strconv.FormatInt(j.ID, 10), State: jobState(j.State), File: filepath.Base(j.Path),
		Worker: s.workerOf(ctx, d, j), Result: resultJSON{Warnings: 0},
	}
	if j.PutBack {
		at := j.PutBackAt
		if at == nil {
			at = j.FinishedAt
		}
		pb := &putBackJSON{}
		if at != nil {
			pb.At = at.UTC().Format(time.RFC3339)
		}
		v.PutBack = pb
	}
	if lib, err := d.libraries.GetLibrary(ctx, j.LibraryID); err == nil {
		v.Library = lib.Name
	}
	if wf, err := d.flows.Get(ctx, j.WorkflowID); err == nil {
		v.Workflow = wf.Name
	}
	v.QueuedAt = timeJSON(&j.QueuedAt)
	v.StartedAt = timeJSON(j.StartedAt)
	v.FinishedAt = timeJSON(j.FinishedAt)
	if j.StartedAt != nil && j.FinishedAt != nil {
		ms := j.FinishedAt.Sub(*j.StartedAt).Milliseconds()
		v.TookMs = &ms
	}
	v.Result.SizeBefore = derefInt(j.SizeBefore)
	v.Result.SizeAfter = j.SizeAfter
	v.Result.Outcome = nonEmpty(outcomeOf(j))
	v.Result.FailedStep = nonEmpty(j.FailedStep)
	v.Result.Reason = nonEmpty(j.Reason)
	v.Result.OriginalLeftInPlace = originalLeftInPlace(j)
	// A waiting job's own sentence (a retry's "try 1 of 3 failed") gives way while a disk is short: the space
	// is what holds it now. With space back, the row's own sentence returns on the next list.
	if j.State == jobs.Waiting || j.State == jobs.RetryWait {
		if why := d.waitingReason(j.LibraryID); why != "" {
			v.Result.Reason = &why
		} else if why := d.queue.LeftReason(j.ID); why != "" {
			// A worker left this job for a faster peer (speed.go); it says so until a worker takes it.
			v.Result.Reason = &why
		}
	}
	v.Result.Warnings = s.countWarnings(ctx, d, j.ID)
	if j.State == jobs.Running {
		v.Step = s.latestStep(ctx, d, j)
		if d.bus != nil {
			if p, ok := d.bus.LiveProgress(j.ID); ok {
				v.Progress = progressOf(p)
				v.Encoder = nonEmpty(p.Encoder)
			}
		}
	}
	return v
}

// progressJSON is a running job's live numbers as the Jobs list, the overview and the global stream send them. Speed,
// time left and frame rate are null until the encode knows them; the percent is there once the source's length is.
type progressJSON struct {
	Pct   float64  `json:"pct"`
	Speed *float64 `json:"speed"`
	EtaMs *int64   `json:"etaMs"`
	FPS   *float64 `json:"fps"`
	// Pass and Passes are a two-pass encode's "Pass 1 of 2"; they are left out of a one-pass encode's
	// progress. Pct and etaMs already cover both passes, so the bar does not move back at pass 2.
	Pass   int `json:"pass,omitempty"`
	Passes int `json:"passes,omitempty"`
}

// progressOf is a live progress as the wire shapes it: a zero speed, time left or frame rate is not known, so null.
func progressOf(p events.Progress) *progressJSON {
	out := &progressJSON{Pct: p.Pct, Pass: p.Pass, Passes: p.Passes}
	if p.Speed > 0 {
		out.Speed = &p.Speed
	}
	if p.ETAms > 0 {
		out.EtaMs = &p.ETAms
	}
	if p.FPS > 0 {
		out.FPS = &p.FPS
	}
	return out
}

// latestStep is the step a running job reached last, with the workflow's step count. nil when no step has started.
func (s *Server) latestStep(ctx context.Context, d *jobDeps, j jobs.Job) *stepRefJSON {
	return latestStepOf(ctx, d.bus, d.flows, j)
}

// workflowReader is what a step's count needs: the workflow, and one revision of it.
type workflowReader interface {
	Get(ctx context.Context, id int64) (flow.Workflow, error)
	Revision(ctx context.Context, id int64, rev int) (flow.Revision, error)
}

// workKinds are the lines a run writes while a step works, with that step on them. A plan's own
// lines (step_start, decision, and the note lines it writes with them) carry a step too, but they
// are all written before any step does anything, so they cannot say where the run is.
var workKinds = map[events.Kind]bool{
	events.KindCommand: true, events.KindProgress: true, events.KindSize: true,
	events.KindMove: true, events.KindWarning: true, events.KindError: true,
	events.KindProbe: true,
}

// latestStepOf is the step a running job is in, with the workflow's step count. nil when no step
// has started or the event store is not there. The Workers page ("Now") and the Jobs list share it.
func latestStepOf(ctx context.Context, bus *events.Bus, flows workflowReader, j jobs.Job) *stepRefJSON {
	if bus == nil {
		return nil
	}
	starts, _, err := bus.Query(ctx, events.Filter{JobID: j.ID, Kind: events.KindStepStart}, events.Page{Limit: 1, Newest: true})
	if err != nil || len(starts) == 0 {
		return nil
	}
	// Every step_start is written when the steps are planned, so the newest one is the last planned
	// step, not the step the run is in (a Job row said "Save" while Video encoded). The step is the
	// one the run's newest working line belongs to — of the current attempt: an earlier attempt's
	// error line under Save must not name Save while the new attempt checks the original.
	var ref *stepRefJSON
	evs, _, err := bus.Query(ctx, events.Filter{JobID: j.ID, Attempt: j.Attempt}, events.Page{Limit: 50, Newest: true})
	if err == nil {
		for _, e := range evs {
			if e.StepIndex == 0 || !workKinds[e.Kind] {
				continue
			}
			ref = &stepRefJSON{Index: e.StepIndex, Name: e.StepName}
			break
		}
	}
	if ref == nil {
		// No working line yet: the run is still checking the original before its first step. Name the
		// first step with work to do, which is the one that will do it.
		decs, _, derr := bus.Query(ctx, events.Filter{JobID: j.ID, Kind: events.KindDecision}, events.Page{Limit: 50})
		if derr == nil {
			for _, e := range onAttempt(decs, j.Attempt) {
				if e.Port == "work" {
					ref = &stepRefJSON{Index: e.StepIndex, Name: e.StepName}
					break
				}
			}
		}
	}
	if ref == nil {
		ref = &stepRefJSON{Index: starts[0].StepIndex, Name: starts[0].StepName}
	}
	// The revision this job ran, not the workflow's current one: a publish since it was queued
	// may have changed the step count.
	rev := j.WorkflowRev
	if wf, err := flows.Get(ctx, j.WorkflowID); err == nil {
		if rev == 0 {
			rev = wf.CurrentRev
		}
		if rev > 0 {
			if r, err := flows.Revision(ctx, j.WorkflowID, rev); err == nil {
				ref.Count = len(r.Flow.Steps)
			}
		}
	}
	return ref
}

// countWarnings counts the warning lines of a job. An unreadable event store counts as none.
func (s *Server) countWarnings(ctx context.Context, d *jobDeps, id int64) int {
	if d.bus == nil {
		return 0
	}
	evs, _, err := d.bus.Query(ctx, events.Filter{JobID: id, Kind: events.KindWarning}, events.Page{Limit: 500})
	if err != nil {
		return 0
	}
	return len(evs)
}

// parseJobFilter reads the list's library, workflow, worker and date filters. Every one is optional. It returns the
// filter, or the parameter that is wrong and a plain sentence saying so ("" when all are well formed).
func parseJobFilter(q url.Values) (jobs.ListFilter, string, string) {
	var f jobs.ListFilter
	for _, p := range []struct {
		name string
		dst  *int64
	}{{"library", &f.LibraryID}, {"workflow", &f.WorkflowID}} {
		v := q.Get(p.name)
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return f, p.name, "That " + p.name + " isn't one this list gave."
		}
		*p.dst = n
	}
	f.WorkerID = q.Get("worker")
	from, ok := parseDay(q.Get("from"))
	if !ok {
		return f, "from", "The from date must be a day, as YYYY-MM-DD."
	}
	to, ok := parseDay(q.Get("to"))
	if !ok {
		return f, "to", "The to date must be a day, as YYYY-MM-DD."
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return f, "from", "The from date is after the to date."
	}
	f.QueuedFrom = from
	if !to.IsZero() {
		f.QueuedBefore = to.AddDate(0, 0, 1) // to is inclusive: up to the start of the next day
	}
	return f, "", ""
}

// parseDay reads an optional YYYY-MM-DD day at the server's midnight. "" is zero, and ok is false for a day that
// isn't one.
func parseDay(s string) (t time.Time, ok bool) {
	if s == "" {
		return time.Time{}, true
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	return t, err == nil
}

// listJobs is GET /jobs?state=&library=&workflow=&worker=&from=&to=&limit=&cursor=, newest first. The filters
// combine with AND. cursor is the last id of the previous page.
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	d := s.jobs.Load()
	if d == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" {
		state = "all"
	}
	shown, ok := shownFilter[state]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "That isn't a job state the list shows.", "state", 0)
		return
	}
	limit, ok := parseInt(q.Get("limit"), 100, 1, 500)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "The limit must be a number from 1 to 500.", "limit", 0)
		return
	}
	var before int64
	if c := q.Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "That cursor isn't one this list gave.", "cursor", 0)
			return
		}
		before = n
	}
	filter, field, msg := parseJobFilter(q)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", msg, field, 0)
		return
	}
	filter.Shown, filter.BeforeID, filter.Limit = shown, before, limit
	rows, err := d.queue.List(ctx, filter)
	if err != nil {
		internalError(w)
		return
	}
	counts, err := d.queue.Counts(ctx, filter)
	if err != nil {
		internalError(w)
		return
	}
	page := jobsPageJSON{Counts: countsOf(counts), Items: make([]jobJSON, 0, len(rows))}
	for _, j := range rows {
		page.Items = append(page.Items, s.view(ctx, d, j))
	}
	if len(rows) == limit {
		next := strconv.FormatInt(rows[len(rows)-1].ID, 10)
		page.Next = &next
	}
	writeJSON(w, http.StatusOK, page)
}

// getJob is GET /jobs/{id}: the job's detail page data.
func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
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
	j, err := d.queue.Get(r.Context(), id)
	if errors.Is(err, jobs.ErrNotFound) {
		writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	detail, err := s.detail(r.Context(), s.ready.Load(), d, j)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// neighbours is GET /jobs/{id}/neighbours?state=&library=&workflow=&worker=&from=&to=: the ids just above and
// below a job in the list GET /jobs shows for the same state and filters.
func (s *Server) neighbours(w http.ResponseWriter, r *http.Request) {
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
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "all"
	}
	shown, ok := shownFilter[state]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "That isn't a job state the list shows.", "state", 0)
		return
	}
	filter, field, msg := parseJobFilter(r.URL.Query())
	if msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", msg, field, 0)
		return
	}
	filter.Shown = shown
	prev, next, err := d.queue.Neighbours(r.Context(), id, filter)
	if errors.Is(err, jobs.ErrNotFound) {
		writeError(w, http.StatusNotFound, "job_not_found", "That job isn't in this list.", "", 0)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]*string{"prev": idOrNil(prev), "next": idOrNil(next)})
}

func parseJobID(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

// parseInt reads an optional integer in [lo, hi]. An empty value is def.
func parseInt(s string, def, lo, hi int) (int, bool) {
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

func countsOf(c map[jobs.State]int) countsJSON {
	out := countsJSON{
		Waiting: c[jobs.Waiting] + c[jobs.RetryWait],
		Running: c[jobs.Running], Failed: c[jobs.Failed], Done: c[jobs.Done], Skipped: c[jobs.Skipped],
	}
	out.All = out.Waiting + out.Running + out.Failed + out.Done + out.Skipped
	return out
}

func timeJSON(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	return &s
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func idOrNil(id int64) *string {
	if id == 0 {
		return nil
	}
	s := strconv.FormatInt(id, 10)
	return &s
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// jobDetailJSON is GET /jobs/{id} as types.ts shapes JobDetail. logs is [] until the page builds it from the events
// (jobevents.go), and timeLeftMs is null (no live progress is emitted yet). media comes from the job's probe events
// (jobmedia.go).
type jobDetailJSON struct {
	Job             jobJSON        `json:"job"`
	Path            string         `json:"path"`
	Workflow        string         `json:"workflow"`
	Worker          string         `json:"worker"`
	Attempt         int            `json:"attempt"`
	StartedAt       *string        `json:"startedAt"`
	TookMs          *int64         `json:"tookMs"`
	SizeBeforeBytes int64          `json:"sizeBeforeBytes"`
	SizeAfterBytes  *int64         `json:"sizeAfterBytes"`
	FinishedAt      *string        `json:"finishedAt"`
	WrittenAt       *string        `json:"writtenAt"`
	OutputPath      *string        `json:"outputPath"`
	TimeLeftMs      *int64         `json:"timeLeftMs"`
	Original        originalJSON   `json:"original"`
	PutBack         *putBackJSON   `json:"putBack"`
	Failure         *failureJSON   `json:"failure"`
	SkipReason      *string        `json:"skipReason"`
	Steps           []stepJSON     `json:"steps"`
	Logs            []any          `json:"logs"`
	Media           []mediaRowJSON `json:"media"`
	History         []historyJSON  `json:"history"`
}

type originalJSON struct {
	Action string  `json:"action"`
	Until  *string `json:"until"`
}

type failureJSON struct {
	Step        string `json:"step"`
	Reason      string `json:"reason"`
	NextAction  string `json:"nextAction"`
	ActionLabel string `json:"actionLabel"`
}

// stepJSON is one step of the job (types.ts JobStep). Its outcome comes from the step's start and end events.
type stepJSON struct {
	Index      int    `json:"index"`
	Name       string `json:"name"`
	Outcome    string `json:"outcome"`
	DurationMs *int64 `json:"durationMs"`
	// id is the step's id in the workflow (what a failed run names), kept for the page's failure line only.
	id string
}

// stepTimesRecordedFrom is when #1021 (job log step times, e627d5ce, merged 2026-12-03 00:38Z) began writing each
// step's own time into its end event. A run that started before it wrote the plan-time elapsed instead, which reads as
// about 0 s, so its steps show no time. A pre-#1021 binary that ran after this date still writes that ~0 s, and nothing
// in the events marks it.
var stepTimesRecordedFrom = time.Date(2026, 12, 3, 0, 38, 0, 0, time.UTC)

// stepTimesRecorded says whether the shown attempt's step times are the steps' own (see stepTimesRecordedFrom). A run is
// old if either its run start or the earliest of its own step events is before the boundary. The events alone can read
// as new for an old run: a late remote event is stamped with the server's clock (workerTS). The start alone can misdate
// one too: a requeue clears the start but keeps the attempt. A run with no start (never claimed, or requeued) is decided
// by its events alone, and a job with neither keeps the times it has.
func stepTimesRecorded(evs []events.Event, startedAt *time.Time) bool {
	var first time.Time
	for _, e := range evs {
		if !e.TS.IsZero() && (first.IsZero() || e.TS.Before(first)) {
			first = e.TS
		}
	}
	if !first.IsZero() && first.Before(stepTimesRecordedFrom) {
		return false
	}
	return startedAt == nil || !startedAt.Before(stepTimesRecordedFrom)
}

// steps pairs each step's start and end events by index, in the order the steps started.
func (s *Server) steps(ctx context.Context, d *jobDeps, j jobs.Job) []stepJSON {
	if d.bus == nil {
		return []stepJSON{}
	}
	// Only the latest attempt's steps count: an earlier attempt that failed in a step must not stretch that step.
	starts, _ := s.kindEvents(ctx, d, j.ID, events.KindStepStart)
	ends, _ := s.kindEvents(ctx, d, j.ID, events.KindStepEnd)
	starts, ends = onAttempt(starts, j.Attempt), onAttempt(ends, j.Attempt)
	endBy := map[int]events.Event{}
	for _, e := range ends {
		endBy[e.StepIndex] = e
	}
	// A step whose decision was "nothing" did no work: the page says "Nothing to do", not "Done".
	decisions, _ := s.kindEvents(ctx, d, j.ID, events.KindDecision)
	decisions = onAttempt(decisions, j.Attempt)
	nothing := map[int]bool{}
	for _, e := range decisions {
		if e.Port == "nothing" {
			nothing[e.StepIndex] = true
		}
	}
	// A running job shows only the steps that have begun. Every step_start is written when the plan is
	// made, so listing them all would say Audio and Save are running before they start. The step the run
	// is in is its newest working line's (latestStepOf); the steps before it have finished, and the ones
	// after it are left out until they begin.
	running := 0
	if j.State == jobs.Running {
		if ref := latestStepOf(ctx, d.bus, d.flows, j); ref != nil {
			running = ref.Index
		}
	}
	// A step after the one the run failed in never began: whatever its plan-time decision said, it did
	// not do that, so it is skipped rather than "nothing".
	failedIndex := 0
	if j.FailedStep != "" {
		for _, st := range starts {
			if st.StepID == j.FailedStep {
				failedIndex = st.StepIndex
				break
			}
		}
	}
	// A requeue clears the job's run start but keeps its attempt, which keeps its own start (job_attempts.started_at):
	// the rule reads that when the job has no start.
	startedAt := j.StartedAt
	if startedAt == nil && d.queue != nil {
		if atts, err := d.queue.Attempts(ctx, j.ID); err == nil {
			for _, a := range atts {
				if a.Number == j.Attempt {
					at := a.StartedAt
					startedAt = &at
				}
			}
		}
	}
	timed := stepTimesRecorded(append(append([]events.Event{}, starts...), ends...), startedAt)
	out := []stepJSON{}
	for _, st := range starts {
		if running > 0 && st.StepIndex > running {
			continue
		}
		step := stepJSON{Index: st.StepIndex, Name: st.StepName, id: st.StepID}
		if end, ok := endBy[st.StepIndex]; ok {
			// The end carries the step's own time (it starts when the step starts and the run's end
			// writes it), not the distance between the two end lines, which share the run's last moment.
			// A run from before #1021 wrote a plan-time figure here, not the step's time: no time is recorded.
			if timed {
				ms := end.DurationMS
				step.DurationMs = &ms
			}
			step.Outcome = "done"
			// A step whose decision was "nothing" did no work: the page says "Nothing to do", not "Done".
			if nothing[st.StepIndex] {
				step.Outcome = "nothing"
			}
			// A step ends failed when the run failed in it: its end is at error level (the engine writes it so).
			if end.Level == events.LevelError {
				step.Outcome = "failed"
			}
		} else if j.State == jobs.Running {
			// Its end is written when the run finishes, so a step before the one the run is in has finished
			// without one; only the step the run is in is still going.
			switch {
			case st.StepIndex == running:
				step.Outcome = "running"
			case nothing[st.StepIndex]:
				step.Outcome = "nothing"
			default:
				step.Outcome = "done"
			}
		} else if j.FailedStep != "" && j.FailedStep == st.StepID {
			// The run failed at this step (matched by its id, the name the engine stores in failed_step).
			step.Outcome = "failed"
		} else if failedIndex > 0 && st.StepIndex > failedIndex {
			// The run failed before this step began; it never did its decision.
			step.Outcome = "skipped"
		} else if nothing[st.StepIndex] {
			// The step decided it had nothing to do, and the run ended before any step began.
			step.Outcome = "nothing"
		} else {
			step.Outcome = "skipped"
		}
		out = append(out, step)
	}
	return out
}

// kindEvents reads every event of one kind for a job, oldest first.
func (s *Server) kindEvents(ctx context.Context, d *jobDeps, id int64, kind events.Kind) ([]events.Event, error) {
	var all []events.Event
	page := events.Page{Limit: 500}
	for {
		evs, next, err := d.bus.Query(ctx, events.Filter{JobID: id, Kind: kind}, page)
		if err != nil {
			return all, err
		}
		all = append(all, evs...)
		if len(evs) < page.Limit || len(all) >= maxJobLog {
			return all, nil
		}
		page.Cursor = next.Cursor
	}
}

// detail builds the job's detail page data.
func (s *Server) detail(ctx context.Context, rs *Deps, d *jobDeps, j jobs.Job) (jobDetailJSON, error) {
	head := s.view(ctx, d, j)
	evs, err := s.jobEvents(ctx, d, j.ID, 0)
	if err != nil {
		return jobDetailJSON{}, err
	}
	hist := historyFrom(evs)
	out := jobDetailJSON{
		Job: head, Path: j.Path, Workflow: head.Workflow, Worker: head.Worker, Attempt: j.Attempt,
		StartedAt: head.StartedAt, TookMs: head.TookMs, SizeBeforeBytes: s.sizeBeforeOf(ctx, d, j),
		SizeAfterBytes: j.SizeAfter, FinishedAt: head.FinishedAt, OutputPath: nonEmpty(j.OutputPath),
		SkipReason: nonEmpty(j.SkipReason), Steps: s.steps(ctx, d, j), Logs: []any{}, Media: mediaRowsOf(evs, j.Attempt), History: hist,
		PutBack: head.PutBack,
	}
	// The new file is written when the job finishes with an output. The time is the finish time: no separate
	// write time is recorded yet.
	if j.OutputPath != "" && head.FinishedAt != nil {
		out.WrittenAt = head.FinishedAt
	}
	orig, err := s.originalOf(ctx, rs, j)
	if err != nil {
		return jobDetailJSON{}, err
	}
	out.Original = orig
	if j.State == jobs.Failed {
		// actionLabel is the failure button's short text, not the next-step sentence, which the page shows
		// as its own line. The three replace failures are refused a retry (S3-6a), so they get no button:
		// an empty label is how the page knows to hide it.
		label := "Retry"
		if _, refused := jobs.RetryRefused(j.FailureCode); refused {
			label = ""
		}
		out.Failure = &failureJSON{Step: failedStepName(out.Steps, j.FailedStep), Reason: j.Reason, NextAction: j.NextAction, ActionLabel: label}
	}
	return out, nil
}

// originalOf is page 05's Original line: what happened to the job's original. The replace journal's latest row for
// the job is the record: a settled swap left the original in the trash, until = when the sweep removes it (the trash
// time plus the same keep-days it uses), and a purge took it away. A job with no row never replaced its original:
// kept because bigger, skipped, or written elsewhere. A job that has not finished yet says only that. A failed
// journal read is an error: the page shows its error state rather than claiming the original is intact.
func (s *Server) originalOf(ctx context.Context, rs *Deps, j jobs.Job) (originalJSON, error) {
	out := originalJSON{Action: "not_yet"}
	if !j.State.Finished() {
		return out, nil
	}
	out.Action = "not_touched"
	if j.PutBack {
		out.Action = "restored"
		return out, nil
	}
	if rs == nil || rs.DB == nil {
		return out, nil
	}
	last, updated, ok, err := safety.ForJob(ctx, rs.DB, j.ID)
	if err != nil {
		return originalJSON{}, err
	}
	if !ok {
		return out, nil
	}
	switch last.State {
	case safety.StateDone:
		days, _ := safety.NewJournal(rs.DB).KeepDays(ctx)
		until := utcJSON(updated.Add(time.Duration(days) * 24 * time.Hour))
		out.Action, out.Until = "trashed", &until
	case safety.StatePurged:
		out.Action = "deleted"
	}
	return out, nil
}

// workerOf is the worker that ran a job's latest attempt. The job row clears its worker when it finishes, so the
// attempt is the record; the row's own worker is the fallback while nothing is recorded.
// The worker a job ran on, by the name the Workers page shows (the row's worker is a name, never the raw id). A job no
// worker has taken is "".
func (s *Server) workerOf(ctx context.Context, d *jobDeps, j jobs.Job) string {
	id := j.WorkerID
	if attempts, err := d.queue.Attempts(ctx, j.ID); err == nil && len(attempts) > 0 {
		if w := attempts[len(attempts)-1].WorkerID; w != "" {
			id = w
		}
	}
	if id == "" {
		return ""
	}
	rs := s.ready.Load()
	if rs == nil {
		return ""
	}
	return s.workerName(ctx, rs, id)
}

// onAttempt keeps the events of one attempt, in their order.
func onAttempt(evs []events.Event, attempt int) []events.Event {
	var out []events.Event
	for _, e := range evs {
		if e.Attempt == attempt {
			out = append(out, e)
		}
	}
	return out
}

// failedStepName is the display name of the step a run failed at (by its id), so the page reads "Failed at Save". The id
// is kept when no step matches it.
func failedStepName(steps []stepJSON, id string) string {
	for _, st := range steps {
		if st.id == id {
			return st.Name
		}
	}
	return id
}

// sizeBeforeOf is a job's size before the run: the one its run wrote, or while it runs, the size the library
// recorded for its file.
func (s *Server) sizeBeforeOf(ctx context.Context, d *jobDeps, j jobs.Job) int64 {
	if j.SizeBefore != nil {
		return *j.SizeBefore
	}
	if j.State != jobs.Running {
		return 0
	}
	n, err := d.queue.SourceSize(ctx, j.ID)
	if err != nil {
		return 0
	}
	return n
}
