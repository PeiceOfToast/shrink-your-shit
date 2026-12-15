// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"fmt"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
)

// The pause is the person's: "Pause" on one worker, or "Pause all" for every worker. A paused worker claims no new
// job. Finish lets the running files end; Stop now cancels them and puts each job back to waiting (not a try, and
// no temp file left). The pause is stored in settings, so it survives a restart.

// StopReason is the words a Stop now leaves on a job it put back to waiting, on this computer and on a paired one.
const StopReason = "stopped for a pause"

// AllKey is the stored pause for every worker at once.
const AllKey = "workers.all.paused"

// PauseKey is the stored pause for one worker.
func PauseKey(id string) string { return "workers." + id + ".paused" }

// Status is what the page shows of a worker's pause.
type Status struct {
	// Paused is true when this worker takes no new job: its own pause or the pause for all.
	Paused bool
	// PausedGlobally is the pause for all workers.
	PausedGlobally bool
	// Finishing is how many files are still running while the worker is paused.
	Finishing int
}

// Status reads the pause and what is still running.
func (w *Worker) Status() Status {
	w.pmu.Lock()
	own, all := w.own, w.all
	w.pmu.Unlock()
	w.mu.Lock()
	running := len(w.stops)
	w.mu.Unlock()
	st := Status{Paused: own || all, PausedGlobally: all}
	if st.Paused {
		st.Finishing = running
	}
	return st
}

// Pause stops this worker taking new jobs. finish=false (Stop now) also cancels each running file: its job goes back
// to waiting, and the attempt is not counted.
func (w *Worker) Pause(ctx context.Context, finish bool) error {
	return w.setPause(ctx, PauseKey(w.cfg.WorkerID), true, finish)
}

// Resume lets this worker take jobs again. A pause for all still holds it.
func (w *Worker) Resume(ctx context.Context) error {
	return w.setPause(ctx, PauseKey(w.cfg.WorkerID), false, false)
}

// PauseAll pauses every worker. This engine is the only one this process runs.
func (w *Worker) PauseAll(ctx context.Context, finish bool) error {
	return w.setPause(ctx, AllKey, true, finish)
}

// StartAll lifts the pause for all workers. A pause this worker has of its own still holds it.
func (w *Worker) StartAll(ctx context.Context) error {
	return w.setPause(ctx, AllKey, false, false)
}

// setPause changes one of the two stored pauses, persists it, and acts on it: a pause that stops now cancels every
// running file, and any change wakes the slots so a resume claims again.
func (w *Worker) setPause(ctx context.Context, key string, paused, finish bool) error {
	w.pmu.Lock()
	before := w.own || w.all
	if key == AllKey {
		w.all = paused
	} else {
		w.own = paused
	}
	now := w.own || w.all
	w.pmu.Unlock()
	if w.cfg.DB != nil {
		if err := settings.SetFlag(ctx, w.cfg.DB, key, paused); err != nil {
			return fmt.Errorf("save the pause: %w", err)
		}
	}
	if paused && !finish {
		w.mu.Lock()
		ids := make([]int64, 0, len(w.stops))
		for id := range w.stops {
			ids = append(ids, id)
		}
		w.mu.Unlock()
		w.pmu.Lock()
		for _, id := range ids {
			w.stoppedForPause[id] = true
		}
		w.pmu.Unlock()
		for _, id := range ids {
			w.CancelJob(id)
		}
	}
	switch {
	case now && !before:
		w.record(events.KindNote, events.LevelInfo, 0, 0, "worker.paused",
			"Paused: no new files start. Running files finish.")
		if !finish {
			w.record(events.KindNote, events.LevelInfo, 0, 0, "worker.paused",
				"Stop now: running files were stopped and go back to waiting.")
		}
	case !now && before:
		w.record(events.KindNote, events.LevelInfo, 0, 0, "worker.resumed", "Resumed: new files can start.")
		w.Wake()
	}
	return nil
}

// loadPause reads the stored pauses when the worker starts, so a restart keeps the pause.
func (w *Worker) loadPause(ctx context.Context) {
	if w.cfg.DB == nil {
		return
	}
	w.own = settings.Get(ctx, w.cfg.DB, PauseKey(w.cfg.WorkerID), false)
	w.all = settings.Get(ctx, w.cfg.DB, AllKey, false)
}

// paused says whether a slot may claim a job now.
func (w *Worker) paused() bool {
	w.pmu.Lock()
	defer w.pmu.Unlock()
	return w.own || w.all
}

// takePauseStop reports whether the run of job id was stopped by a pause, and forgets it.
func (w *Worker) takePauseStop(id int64) bool {
	w.pmu.Lock()
	defer w.pmu.Unlock()
	stopped := w.stoppedForPause[id]
	delete(w.stoppedForPause, id)
	return stopped
}
