// The live wiring with a fake stream and a fake scheduler: the shell reloads the summary on summary frames and refreshes
// every open page on job, scan and library frames and on resync; a job's stream reloads on log lines but not on
// progress. Refreshes are coalesced: a burst is one load per window.
import assert from "node:assert/strict";
import { test } from "node:test";
import { coalesce, startJobWire, startLiveWire } from "./live.ts";
import { liveProgress, resetLiveProgress, setLiveProgress, parseProgressFrame } from "./progressLive.ts";
import { onRefresh } from "./refresh.ts";
import type { EventsOptions, Frame } from "./events.ts";

function opener() {
  const made: { opts: EventsOptions | null; closed: boolean } = { opts: null, closed: false };
  const open = (o: EventsOptions) => {
    made.opts = o;
    return () => {
      made.closed = true;
    };
  };
  return { made, open };
}

// Scheduled runs wait until flush(); the window length is recorded.
function scheduler() {
  const queue: (() => void)[] = [];
  const windows: number[] = [];
  const schedule = (fn: () => void, ms: number) => {
    windows.push(ms);
    queue.push(fn);
  };
  const flush = () => {
    while (queue.length) queue.shift()!();
  };
  return { schedule, flush, windows, pending: () => queue.length };
}

const frame = (kind: string): Frame => ({ seq: 1, kind, data: {} });

test("the shell: a summary frame reloads the status line and the overview, after the window", () => {
  const o = opener();
  const s = scheduler();
  let summary = 0;
  let overview = 0;
  let jobs = 0;
  const offO = onRefresh(() => overview++, ["overview"]);
  const offJ = onRefresh(() => jobs++, ["jobs"]);
  startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
  o.made.opts!.onFrame(frame("summary"));
  assert.equal(summary, 0, "not yet: the window has not run");
  s.flush();
  assert.equal(summary, 1);
  assert.equal(overview, 1);
  assert.equal(jobs, 0);
  offO();
  offJ();
});

test("a burst of job, scan and library frames is one refresh of the open pages", () => {
  const o = opener();
  const s = scheduler();
  let refresh = 0;
  let summary = 0;
  const off = onRefresh(() => refresh++);
  startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
  for (let i = 0; i < 5; i++) o.made.opts!.onFrame(frame(i % 2 ? "scan.progress" : "job.state"));
  o.made.opts!.onFrame(frame("progress"));
  // One window for the pages and one for the status line (job frames change its worker count), not one per frame.
  assert.equal(s.pending(), 2, "two windows for the burst: pages and status line");
  s.flush();
  assert.equal(refresh, 1);
  assert.equal(summary, 1);
  off();
});

test("a frame after a window runs gets its own window", () => {
  const o = opener();
  const s = scheduler();
  let refresh = 0;
  const off = onRefresh(() => refresh++);
  startLiveWire({ reloadSummary: () => {}, open: o.open, schedule: s.schedule });
  o.made.opts!.onFrame(frame("job.done"));
  s.flush();
  o.made.opts!.onFrame(frame("library.changed"));
  s.flush();
  assert.equal(refresh, 2);
  off();
});

test("a resync reloads the summary and refreshes every open page, each once per window", () => {
  const o = opener();
  const s = scheduler();
  let summary = 0;
  let refresh = 0;
  const off = onRefresh(() => refresh++);
  startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
  o.made.opts!.onResync();
  o.made.opts!.onResync();
  s.flush();
  assert.equal(summary, 1);
  assert.equal(refresh, 1);
  off();
});

test("a job's log stream reloads once per window on each line, not on progress; it closes with its stop", () => {
  const o = opener();
  const s = scheduler();
  let reloads = 0;
  const stop = startJobWire({ job: "j-1", reload: () => reloads++, open: o.open, schedule: s.schedule });
  assert.equal(o.made.opts!.job, "j-1");
  o.made.opts!.onFrame(frame("run_start"));
  o.made.opts!.onFrame(frame("step_end"));
  o.made.opts!.onFrame(frame("progress"));
  s.flush();
  assert.equal(reloads, 1, "two lines in one window are one reload");
  stop();
  assert.equal(o.made.closed, true);
});

test("coalesce: calls in a window run once, and a call after the run schedules again", () => {
  const s = scheduler();
  let n = 0;
  const soon = coalesce(() => n++, 1000, s.schedule);
  soon();
  soon();
  soon();
  assert.equal(s.pending(), 1);
  s.flush();
  assert.equal(n, 1);
  soon();
  s.flush();
  assert.equal(n, 2);
});

test("a progress frame goes to the live progress store and refreshes no page", () => {
  resetLiveProgress();
  const { made, open } = opener();
  let refreshes = 0;
  let summaries = 0;
  const off = onRefresh(() => {
    refreshes += 1;
  });
  const stop = startLiveWire({
    reloadSummary: () => {
      summaries += 1;
    },
    open,
    schedule: () => {},
  });
  made.opts!.onFrame({ seq: 9, kind: "progress", data: { jobId: "j1", step: null, pct: 42, speed: 2.3, etaMs: null, fps: 38, encoder: "Intel Quick Sync" } });
  assert.equal(liveProgress("j1")?.pct, 42);
  assert.equal(refreshes, 0);
  assert.equal(summaries, 0);
  off();
  stop();
  resetLiveProgress();
});

test("a job's end or retry (job.* frames) clears its live progress, so an old attempt's percent is never shown", () => {
  resetLiveProgress();
  const { made, open } = opener();
  const stop = startLiveWire({ reloadSummary: () => {}, open, schedule: () => {} });
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 80 })!);
  made.opts!.onFrame({ seq: 20, kind: "job.done", data: { jobId: "j1" } });
  assert.equal(liveProgress("j1"), undefined, "the frame that ends the job clears its 80%");
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 80 })!);
  made.opts!.onFrame({ seq: 21, kind: "job.state", data: { jobId: "j1" } });
  assert.equal(liveProgress("j1"), undefined, "a retry's state frame clears the earlier attempt's 80%");
  stop();
  resetLiveProgress();
});

test("a resync clears the live store: a job retried while the stream was down keeps no old entry", () => {
  resetLiveProgress();
  const { made, open } = opener();
  const stop = startLiveWire({ reloadSummary: () => {}, open, schedule: () => {} });
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 80 })!);
  made.opts!.onResync();
  assert.equal(liveProgress("j1"), undefined);
  stop();
  resetLiveProgress();
});

test("a log.counts frame reloads the status line's counts, and no page", () => {
  const o = opener();
  const s = scheduler();
  let summary = 0;
  let overview = 0;
  const off = onRefresh(() => overview++, ["overview"]);
  startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
  o.made.opts!.onFrame(frame("log.counts"));
  s.flush();
  assert.equal(summary, 1, "the status line reloads its new-errors count");
  assert.equal(overview, 0, "no page refetches for it");
  off();
});

test("job and worker frames reload the status line in the same window as the pages", () => {
  for (const kind of ["job.state", "job.done", "job.queued", "worker.changed"]) {
    const o = opener();
    const s = scheduler();
    let summary = 0;
    startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
    o.made.opts!.onFrame(frame(kind));
    o.made.opts!.onFrame(frame(kind));
    s.flush();
    assert.equal(summary, 1, `${kind}: one reload of "converting N of M workers" per window`);
  }
});

test("a scan frame does not reload the status line", () => {
  const o = opener();
  const s = scheduler();
  let summary = 0;
  startLiveWire({ reloadSummary: () => summary++, open: o.open, schedule: s.schedule });
  o.made.opts!.onFrame(frame("scan.progress"));
  s.flush();
  assert.equal(summary, 0);
});
