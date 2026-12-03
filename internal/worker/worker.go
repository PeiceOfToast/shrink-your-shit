// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package worker is the loop that joins jobs and flow: claim a job, run it, write its result. A panic, a cancel or
// a shutdown never leaves a job in running, and a shutdown never counts as a try.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// DefaultTick is the fallback wake for an idle slot, in case a wake is missed.
const DefaultTick = 5 * time.Second

// DefaultShutdownGrace is how long a running job may finish after shutdown starts.
const DefaultShutdownGrace = 30 * time.Second

// Work is a claimed job with everything flow needs to run it. A Work with Err set could not be built (the file or
// the library is gone, or the workflow has no published revision); the worker fails it without running flow.
type Work struct {
	Job jobs.Job
	In  flow.RunInput
	Err error
	// Transient is true when Err is a database read that may work on a later try. The job retries; it does not fail.
	Transient bool
}

// Source is where the worker gets and reports jobs. The built-in source is a thin adapter over jobs; the remote
// client implements the same shape in a later stage.
type Source interface {
	Claim(ctx context.Context, workerID string) (*Work, error)
	Finish(ctx context.Context, id int64, attempt int, r jobs.Result) error
	Requeue(ctx context.Context, id int64, why string) error
	Cancel(ctx context.Context, id int64) error
	// Running says whether the job is still running in the queue. The worker asks once before a run starts, so
	// a cancel that landed between the claim and the run still stops the run before anything is encoded.
	Running(ctx context.Context, id int64) (bool, error)
}

// RunFunc runs one attempt. flow.Run has this shape.
type RunFunc func(ctx context.Context, in flow.RunInput, env flow.Env) flow.Result

// Emitter is the event bus as the worker uses it.
type Emitter interface {
	Emit(events.Event) error
}

// Config is what a worker needs. Zero durations take the defaults above. DataDir holds the raw ffmpeg logs at
// <DataDir>/jobs/<id>/<attempt>.log. Bus may be nil, in which case the worker records nothing.
type Config struct {
	// Slots is the files at once the worker starts with. SlotsNow, when set, is what it may run now: a risen count
	// starts more slots and a lowered one stops extra slots claiming, so a saved setting needs no restart. A slot
	// over the count waits and never kills the job it is running.
	Slots int
	// SlotsNow is read whenever the worker looks at its count; nil keeps Slots fixed. 0 means the worker runs nothing.
	SlotsNow      func() int
	WorkerID      string
	Source        Source
	Run           RunFunc
	Env           flow.Env
	DataDir       string
	Bus           Emitter
	Tick          time.Duration
	ShutdownGrace time.Duration
	// DB holds the pause (settings keys workers.<id>.paused and workers.all.paused). nil means it is not kept.
	DB *store.DB
	// afterClaim is a test seam: it runs after a claim returns and before the job is registered as running.
	afterClaim func(Work)
	// MayClaim is the worker's hours (page 10): whether it may take a new job now. nil means any time.
	// A slot outside the hours waits for its next wake or its next look; a job already running always
	// finishes.
	MayClaim func() bool
	// SharePause marks a library's share down when a job hit a dropped share (S3-7): the job waits
	// for the share instead of failing, and the library stays paused until it is back. nil means no
	// share libraries.
	SharePause SharePause
}

// SharePause is the library's share pause as the worker uses it. *library.Catalog has this shape.
type SharePause interface {
	MarkShareDown(ctx context.Context, libraryID int64) (time.Time, error)
}

// Worker runs jobs from a Source. Each of Slots slots claims and runs its own job, so the files at once run in
// parallel; a Wake reaches every idle slot. With SlotsNow the count may rise or fall while it runs.
type Worker struct {
	cfg Config
	// wake has one token channel per slot: Wake offers a token to each, and a slot that is busy keeps its token
	// for its next idle moment. One channel for all slots would let a single slot drain the queue while the
	// others parked. A risen count adds channels (wmu guards the slice).
	wake []chan struct{}
	wmu  sync.Mutex
	// grow is poked by Wake so a risen count starts its new slots now rather than at the next tick.
	grow chan struct{}

	// mu guards stops: the cancel of each job this worker is running now. The api reaches it through
	// CancelJob when a person cancels a running job (S3-6a).
	mu    sync.Mutex
	stops map[int64]context.CancelFunc

	// pmu guards the pause: own is this worker's pause, all the pause for every worker, and stoppedForPause the
	// jobs a Stop now cancelled, so their run is put back to waiting rather than cancelled.
	pmu             sync.Mutex
	own, all        bool
	stoppedForPause map[int64]bool
}

// New returns a worker with defaults filled in. Slots below 1 means 1.
func New(cfg Config) *Worker {
	if cfg.Slots < 1 {
		cfg.Slots = 1
	}
	if cfg.Tick <= 0 {
		cfg.Tick = DefaultTick
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = DefaultShutdownGrace
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = "local"
	}
	w := &Worker{cfg: cfg, stops: make(map[int64]context.CancelFunc), stoppedForPause: make(map[int64]bool),
		grow: make(chan struct{}, 1)}
	w.wake = make([]chan struct{}, cfg.Slots)
	for i := range w.wake {
		w.wake[i] = make(chan struct{}, 1)
	}
	w.loadPause(context.Background())
	return w
}

// slotsNow is how many files the worker may run now: SlotsNow when it is set, else the count it started with. A
// negative answer runs nothing, like 0: the person's sum is what the page shows, and the worker follows it.
func (w *Worker) slotsNow() int {
	n := w.cfg.Slots
	if w.cfg.SlotsNow != nil {
		n = w.cfg.SlotsNow()
	}
	if n < 0 {
		return 0
	}
	return n
}

// ensureWakeLocked makes sure slot i has its token channel. The caller holds wmu.
func (w *Worker) ensureWakeLocked(i int) {
	for len(w.wake) <= i {
		w.wake = append(w.wake, make(chan struct{}, 1))
	}
}

// wakeAt is the token channel of slot i, made if a risen count reached it first.
func (w *Worker) wakeAt(i int) chan struct{} {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	w.ensureWakeLocked(i)
	return w.wake[i]
}

// CancelJob stops the job if this worker is running it: its run context ends, which kills ffmpeg and lets the
// flow remove its staging. The queue row is cancelled by the caller before this; the run then reports cancelled,
// which the queue treats as already done. It says whether this worker had the job running.
func (w *Worker) CancelJob(id int64) bool {
	w.mu.Lock()
	stop := w.stops[id]
	w.mu.Unlock()
	if stop == nil {
		return false
	}
	stop()
	return true
}

// Wake tells every idle slot that work may be waiting. Call it after a job is enqueued. It never blocks, and a wake
// that arrives while a slot is busy is kept for that slot's next idle moment. It also tells the running worker to
// look at its count, so a saved encoder setting takes effect at once.
func (w *Worker) Wake() {
	w.wmu.Lock()
	chans := w.wake // the channels are never removed; a later append may move the slice, not this copy
	w.wmu.Unlock()
	for _, c := range chans {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	select {
	case w.grow <- struct{}{}:
	default:
	}
}

// Run starts the slots and blocks until ctx is done and every slot has returned. A job running when ctx is done gets
// ShutdownGrace to finish; after that it is cancelled and requeued. With SlotsNow, slots are added as the count
// rises; a slot over the count stops claiming until it may again, so a lowered count lets the running files finish.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	started := 0
	startMore := func() {
		mu.Lock()
		defer mu.Unlock()
		for n := w.slotsNow(); started < n; {
			i := started
			started++
			ch := w.wakeAt(i)
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.slot(ctx, i, ch)
			}()
		}
	}
	startMore()
	// One supervisor watches the count: the tick catches a change whose wake was missed, and Wake pokes it for the
	// common case. Once it has returned, no more slots are added, so waiting for the started ones is safe.
	supDone := make(chan struct{})
	go func() {
		defer close(supDone)
		t := time.NewTicker(w.cfg.Tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				startMore()
			case <-w.grow:
				startMore()
			}
		}
	}()
	<-ctx.Done()
	<-supDone
	wg.Wait()
}

func (w *Worker) slot(ctx context.Context, i int, wake chan struct{}) {
	for ctx.Err() == nil {
		if i >= w.slotsNow() {
			// The count is below this slot's number: it waits without claiming. A running job is never killed by a
			// lowered count; this is only reached between jobs (or on the first look of a newly risen slot).
			w.idle(ctx, wake)
			continue
		}
		if w.paused() {
			// A paused worker starts no new file; a running one finishes or is stopped by the pause itself.
			w.idle(ctx, wake)
			continue
		}
		if w.cfg.MayClaim != nil && !w.cfg.MayClaim() {
			// Outside its hours the worker takes nothing new; a wake (the hours were saved, a job was
			// queued) or the tick brings the slot back for another look.
			w.idle(ctx, wake)
			continue
		}
		work, err := w.cfg.Source.Claim(ctx, w.cfg.WorkerID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.record(events.KindError, events.LevelError, 0, 0, "claim.failed", err.Error())
			w.idle(ctx, wake)
			continue
		}
		if work == nil {
			w.idle(ctx, wake)
			continue
		}
		if w.cfg.afterClaim != nil {
			w.cfg.afterClaim(*work)
		}
		w.execute(ctx, *work)
	}
}

// idle waits for this slot's wake, the fallback tick, or shutdown. It never spins.
func (w *Worker) idle(ctx context.Context, wake chan struct{}) {
	t := time.NewTimer(w.cfg.Tick)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

// execute runs one claimed job and writes its result. The run gets its own context: it ends when the job does, or
// when shutdown has lasted ShutdownGrace, so the write-back below can still reach the database during shutdown.
func (w *Worker) execute(ctx context.Context, work Work) {
	j := work.Job
	wctx := context.WithoutCancel(ctx)

	if work.Err != nil {
		if work.Transient {
			w.finish(wctx, j, jobs.Result{
				Verdict: jobs.VerdictRetry, Reason: "could not read the library right now: " + work.Err.Error(),
				Code: "worker.read_failed", FailedStep: "worker", NextAction: flow.NextTriedAgain,
			})
			return
		}
		w.finish(wctx, j, jobs.Result{
			Verdict: jobs.VerdictFail, Reason: "could not build the run: " + work.Err.Error(),
			Code: "worker.build_failed", FailedStep: "worker", NextAction: flow.NextWorker,
		})
		return
	}

	runCtx, cancel := context.WithCancel(wctx)
	defer cancel()
	w.mu.Lock()
	w.stops[j.ID] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.stops, j.ID)
		w.mu.Unlock()
	}()
	// A pause or Stop now that landed between the claim and this registration found nothing to stop. The file has not
	// started, so its job goes back to waiting (not a try), the same as a Stop now would have left it.
	if w.paused() {
		if err := w.cfg.Source.Requeue(wctx, j.ID, "stopped for a pause"); err != nil {
			w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "requeue.failed", err.Error())
		}
		return
	}
	// A person may have cancelled the job between the claim and this point: the row is already cancelled, and
	// nothing should be encoded for it. A read that fails leaves the run going; if the job really was cancelled,
	// the result write is refused and startup recovery has nothing left to do.
	if running, err := w.cfg.Source.Running(wctx, j.ID); err == nil && !running {
		cancel()
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			t := time.NewTimer(w.cfg.ShutdownGrace)
			defer t.Stop()
			select {
			case <-done:
			case <-t.C:
				cancel()
			}
		case <-done:
		}
	}()

	res, p := w.safeRun(runCtx, work.In)
	if p != nil {
		w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "internal_error",
			fmt.Sprintf("panic in run: %v\n%s", p.value, p.stack))
		w.finish(wctx, j, jobs.Result{
			Verdict: jobs.VerdictFail, Reason: "internal_error", Code: "internal_error",
			FailedStep: "worker", NextAction: flow.NextBug,
		})
		return
	}

	stopping := ctx.Err() != nil
	pausedStop := w.takePauseStop(j.ID)
	r, end := Settle(res, stopping)
	if pausedStop && end == EndCancel {
		// A Stop now was not the person's cancel: the job goes back to waiting, and the attempt is not a try.
		end = EndRequeue
		res.Reason = "stopped for a pause"
	}
	switch end {
	case EndFinish:
		w.finish(wctx, j, r)
	case EndRequeue:
		why := res.Reason
		if stopping {
			why = "shutdown"
		} else if why == flow.ReasonShareDropped && w.cfg.SharePause != nil {
			// The library's share is the reason the job waits: say so on the library (its status
			// and the log), then put the job back to waiting. Not a try, and no original touched.
			if _, err := w.cfg.SharePause.MarkShareDown(wctx, j.LibraryID); err != nil {
				w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "share.mark_failed", err.Error())
			}
		}
		if why == "" {
			why = "requeued"
		}
		if err := w.cfg.Source.Requeue(wctx, j.ID, why); err != nil {
			w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "requeue.failed", err.Error())
		}
	case EndCancel:
		err := w.cfg.Source.Cancel(wctx, j.ID)
		var changed *jobs.ErrChangedSince
		if err != nil && !errors.As(err, &changed) {
			w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "cancel.failed", err.Error())
		}
	}
}

func (w *Worker) finish(ctx context.Context, j jobs.Job, r jobs.Result) {
	if err := w.cfg.Source.Finish(ctx, j.ID, j.Attempt, r); err != nil {
		// The job stays running; startup recovery puts it back. Say so in the log rather than hide it.
		w.record(events.KindError, events.LevelError, j.ID, j.Attempt, "finish.failed", err.Error())
	}
}

type panicked struct {
	value any
	stack []byte
}

// safeRun calls the run function and turns a panic into a value, so one bad job cannot stop the slot.
func (w *Worker) safeRun(ctx context.Context, in flow.RunInput) (res flow.Result, p *panicked) {
	env, closeLog := w.attemptEnv(in)
	defer closeLog()
	defer func() {
		if r := recover(); r != nil {
			p = &panicked{value: r, stack: debug.Stack()}
		}
	}()
	return w.cfg.Run(ctx, in, env), nil
}

// attemptEnv gives this attempt its own raw log. A log that cannot be opened is recorded and the run goes ahead
// without one: the log is evidence, not a reason to skip the file.
func (w *Worker) attemptEnv(in flow.RunInput) (flow.Env, func()) {
	env := w.cfg.Env
	env.Raw = io.Discard
	if w.cfg.DataDir == "" {
		return env, func() {}
	}
	dir := filepath.Join(w.cfg.DataDir, "jobs", strconv.FormatInt(in.JobID, 10))
	path := filepath.Join(dir, strconv.Itoa(in.Attempt)+".log")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.record(events.KindWarning, events.LevelWarn, in.JobID, in.Attempt, "log.unavailable", err.Error())
		return env, func() {}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		w.record(events.KindWarning, events.LevelWarn, in.JobID, in.Attempt, "log.unavailable", err.Error())
		return env, func() {}
	}
	env.Raw = f
	return env, func() { f.Close() }
}

// record writes one event, if there is a bus. A failed emit is dropped: the job's outcome never depends on a log line.
func (w *Worker) record(kind events.Kind, level events.Level, jobID int64, attempt int, code, msg string) {
	if w.cfg.Bus == nil {
		return
	}
	_ = w.cfg.Bus.Emit(events.Event{
		JobID: jobID, Attempt: attempt, Kind: kind, Level: level, Code: code, Message: msg,
		WorkerID: w.cfg.WorkerID, Source: "worker",
	})
}
