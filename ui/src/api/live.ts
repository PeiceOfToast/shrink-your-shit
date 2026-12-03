// The live wiring (shell and job log). Behind the events flag: the app calls these only when isReal("events").
import { openEvents, viewsFor, type EventsOptions, type Frame } from "./events.ts";
import { refreshAll, refreshViews } from "./refresh.ts";
import { clearLiveProgress, jobIdOf, parseProgressFrame, resetLiveProgress, setLiveProgress } from "./progressLive.ts";

type Opener = (o: EventsOptions) => () => void;
type Schedule = (fn: () => void, ms: number) => unknown;

// Live refreshes run at most once per window: a burst (a scan's many frames) makes one load, not one per frame. The
// first call in a window schedules the run; calls until it runs are folded into it.
export const REFRESH_WINDOW_MS = 1000;
export function coalesce(fn: () => void, ms = REFRESH_WINDOW_MS, schedule: Schedule = (f, m) => setTimeout(f, m)): () => void {
  let pending = false;
  return () => {
    if (pending) return;
    pending = true;
    schedule(() => {
      pending = false;
      fn();
    }, ms);
  };
}

// Frames inside one window refresh the union of their views, once: each view's pages load one time, not once per frame.
export function batchViews(run: (views: string[]) => void, ms = REFRESH_WINDOW_MS, schedule: Schedule = (f, m) => setTimeout(f, m)): (views: readonly string[]) => void {
  let pending = new Set<string>();
  let armed = false;
  return (views) => {
    views.forEach((v) => pending.add(v));
    if (armed) return;
    armed = true;
    schedule(() => {
      armed = false;
      const batch = [...pending];
      pending = new Set<string>();
      run(batch);
    }, ms);
  };
}

// The shell's stream: a summary frame reloads the status line; every other frame refreshes the pages whose views it
// names (viewsFor); a resync (or a reconnect after a stale stream) refreshes every open page.
export function startLiveWire(opts: { reloadSummary: () => void; open?: Opener; schedule?: Schedule }): () => void {
  const open = opts.open ?? openEvents;
  const summarySoon = coalesce(opts.reloadSummary, REFRESH_WINDOW_MS, opts.schedule);
  const viewsSoon = batchViews(refreshViews, REFRESH_WINDOW_MS, opts.schedule);
  const allSoon = coalesce(refreshAll, REFRESH_WINDOW_MS, opts.schedule);
  return open({
    onFrame: (f: Frame) => {
      // Live progress goes to the store the cards read; it refreshes no page (viewsFor says so too).
      if (f.kind === "progress") {
        const p = parseProgressFrame(f.data);
        if (p) setLiveProgress(p);
        return;
      }
      // A job.* frame ends or restarts its job: its live entry goes, so the last frame of an old attempt is not shown.
      if (f.kind.startsWith("job.")) {
        const id = jobIdOf(f.data);
        if (id) clearLiveProgress(id);
      }
      // The queue counts and the new-errors count both sit in the status line: a frame for either reloads it. A job or
      // worker frame changes "converting N of M workers" too, so it reloads the line in the same window as the pages
      // (live check de038408: the line trailed /summary by up to 2.7 s when it waited for the next summary frame).
      if (f.kind === "summary" || f.kind === "log.counts" || f.kind.startsWith("job.") || f.kind === "worker.changed") summarySoon();
      const views = viewsFor(f.kind, f.data);
      if (views.length > 0) viewsSoon(views);
    },
    onResync: () => {
      // The stream may have missed job frames: no live entry from before the resync is kept (a retry may have happened).
      resetLiveProgress();
      summarySoon();
      allSoon();
    },
  });
}

// One job's stream, while its log is open and it runs: every log line reloads the job (progress is live only, so it
// doesn't reload anything).
export function startJobWire(opts: { job: string; reload: () => void; open?: Opener; schedule?: Schedule }): () => void {
  const open = opts.open ?? openEvents;
  const soon = coalesce(opts.reload, REFRESH_WINDOW_MS, opts.schedule);
  return open({
    job: opts.job,
    onFrame: (f: Frame) => {
      if (f.kind !== "progress") soon();
    },
    onResync: soon,
  });
}
