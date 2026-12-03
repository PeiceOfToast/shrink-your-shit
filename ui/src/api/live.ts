// The live wiring (shell and job log). Behind the events flag: the app calls these only when isReal("events").
import { openEvents, type EventsOptions, type Frame } from "./events.ts";
import { refreshAll } from "./refresh.ts";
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

// The shell's stream: a summary frame reloads the status line; job, scan and library frames refresh every open page;
// a resync (or a reconnect after a stale stream) does both.
export function startLiveWire(opts: { reloadSummary: () => void; open?: Opener; schedule?: Schedule }): () => void {
  const open = opts.open ?? openEvents;
  const summarySoon = coalesce(opts.reloadSummary, REFRESH_WINDOW_MS, opts.schedule);
  const pagesSoon = coalesce(refreshAll, REFRESH_WINDOW_MS, opts.schedule);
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
      if (f.kind === "summary") summarySoon();
      // A worker's encoder families changed (a test the person asked for): the open pages read again, the Worker page too.
      else if (f.kind.startsWith("job.") || f.kind.startsWith("scan.") || f.kind === "library.changed" || f.kind === "worker.encoders") pagesSoon();
    },
    onResync: () => {
      // The stream may have missed job frames: no live entry from before the resync is kept (a retry may have happened).
      resetLiveProgress();
      summarySoon();
      pagesSoon();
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
