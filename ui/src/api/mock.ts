import type { Attention, HistoryLine, Job, JobDetail, JobNeighbours, JobsActionDone, JobsPage, JobsParams, Language, LogEvent, OnDisk, Overview, ScanAllDone, Summary } from "./types.ts";
import { ATTENTION, OVERVIEW, SUMMARY } from "./fixtures/index.ts";
// Each overview read moves the fake progress on by one more point (capped at 99), so the converting cards move in ?api=mock.
let progressTick = 0;
import { JOBS } from "./fixtures/jobs.ts";
import { jobDetail } from "./fixtures/jobDetail.ts";
import { ApiError } from "./errors.ts";
import { actionOutcome } from "./actionReply.ts";
import { getForcedState, noLibrariesYet, respond } from "./mockState.ts";
import { currentLibraries, reconnectShare } from "./mockLibraries.ts";
import { startEncoderTest, workerName, workersSwitch } from "./mockWorkers.ts";
import { WORKFLOW_ROWS } from "./fixtures/workflowRows.ts";
import { healthFailing } from "./mockSettings.ts";
import { getSeenAt, getSeenSeq, newErrorCount } from "./mockLog.ts";
import { LANGUAGES } from "../format/languages.ts";

// Mock implementation of the API. Route-named functions; shapes come from the page specs.
// The dev state switcher sets a forced state (mockState.ts); pages see it only through these calls.
export { setForcedState, getForcedState, onForcedStateChange } from "./mockState.ts";
export type { ForcedState } from "./mockState.ts";
export * from "./mockLibraries.ts";
export * from "./mockWorkflows.ts";
export * from "./mockWorkers.ts";
export * from "./mockSettings.ts";
export * from "./mockLog.ts";
export * from "./mockSetup.ts";
export * from "./mockFlow.ts";
export * from "./mockTrash.ts";

// The status line reads this even when a page's own call is forced to fail, so it keeps its counts.
// With no libraries nothing converts, queues or fails, and the log is empty.
// The languages the app offers, as workshop's GET /api/v2/languages gives them: [{code, name}], three-letter codes.
export function getLanguages(): Promise<Language[]> {
  return Promise.resolve(LANGUAGES);
}

// The all-workers switch as the summary reports it. While it is off, converting counts only the files still finishing.
function withSwitch(s: Summary): Summary {
  const sw = workersSwitch();
  return { ...s, converting: { ...s.converting, running: sw.paused ? sw.finishing : s.converting.running }, workers: sw };
}

export function getSummary(): Promise<Summary> {
  return respond(
    () => {
      if (noLibrariesYet()) {
        return withSwitch({
          ...SUMMARY,
          converting: { running: 0, workers: SUMMARY.converting.workers },
          queue: 0,
          lastDoneAt: null,
          nextScanAt: null,
          failed24h: 0,
          workersOffline: 0,
          newErrors: 0,
          seenSeq: getSeenSeq(),
          seenAt: null,
          healthFailing: healthFailing(),
        });
      }
      return withSwitch({ ...SUMMARY, newErrors: newErrorCount(), seenSeq: getSeenSeq(), seenAt: getSeenAt(), healthFailing: healthFailing() });
    },
    { failInError: false },
  );
}

export function getOverview(): Promise<Overview> {
  return respond(() => {
    if (noLibrariesYet()) {
      return {
        ...OVERVIEW,
        freed: { ...OVERVIEW.freed, totalBytes: 0, todayBytes: 0, nextReleaseBytes: 0, inTrashBytes: 0 },
        converted: { ...OVERVIEW.converted, total: 0, perDay: 0 },
        waiting: { ...OVERVIEW.waiting, count: 0, nextScanAt: null },
        avgShrink: { pct: 0, secPerGB: 0 },
        series: { days: [] },
        running: [],
        failed24h: { ...OVERVIEW.failed24h, count: 0, pct: 0 },
        last24h: { done: 0, skipped: 0, failed: 0 },
        libraries: [],
        workersOn: !workersSwitch().paused,
      };
    }
    // While the switch is off, only the files still finishing are converting; once they are done nothing is.
    const sw = workersSwitch();
    const base = sw.paused ? OVERVIEW.running.slice(0, sw.finishing) : OVERVIEW.running;
    progressTick += 1;
    const running = base.map((j) => (j.progress ? { ...j, progress: { ...j.progress, pct: Math.min(99, j.progress.pct + progressTick) } } : j));
    return { ...OVERVIEW, running, libraries: currentLibraries(), workersOn: !sw.paused };
  });
}

export function getAttention(): Promise<Attention[]> {
  return respond(() => (noLibrariesYet() ? [] : ATTENTION));
}

// GET /api/v2/jobs filters, as the server reads them (parseJobFilter in internal/api/jobs.go). library and workflow are
// ids from their lists; worker is a worker id ("local" is this computer); from and to are YYYY-MM-DD days on queuedAt,
// both inclusive. They combine with AND. Counts follow them, but not the state tab. An id nobody has lists no jobs.
const DAY = /^\d{4}-\d{2}-\d{2}$/;
function dayOf(v: string | undefined, field: "from" | "to"): string {
  if (!v) return "";
  if (!DAY.test(v) || Number.isNaN(Date.parse(v + "T00:00:00Z"))) throw new ApiError("invalid_request", `The ${field} date must be a day, as YYYY-MM-DD.`, field);
  return v;
}
function onDay(j: Job, from: string, to: string): boolean {
  const day = j.queuedAt ? j.queuedAt.slice(0, 10) : "";
  if (from && (!day || day < from)) return false;
  if (to && (!day || day > to)) return false;
  return true;
}
function countsOf(items: Job[]): JobsPage["counts"] {
  const n = (st: string) => items.filter((j) => j.state === st).length;
  return { all: items.length, waiting: n("waiting"), running: n("running"), failed: n("failed"), done: n("done"), skipped: n("skipped") };
}

// The filters that are not the state, as the server applies them to the list and to the panel's neighbours.
type JobFilters = Pick<JobsParams, "library" | "workflow" | "worker" | "from" | "to">;
function filterBy(items: Job[], params: JobFilters): { items: Job[]; filtered: boolean } {
  // The filters that are not the state. A bad day is refused before anything is read.
  const from = dayOf(params.from, "from");
  const to = dayOf(params.to, "to");
  if (from && to && from > to) throw new ApiError("invalid_request", "The from date is after the to date.", "from");
  const filtered = Boolean(params.library || params.workflow || params.worker || from || to);
  if (params.library) {
    const lib = currentLibraries().find((l) => l.id === params.library);
    items = lib ? items.filter((j) => j.library === lib.name) : [];
  }
  if (params.workflow) {
    const wf = WORKFLOW_ROWS.find((w) => w.id === params.workflow);
    items = wf ? items.filter((j) => j.workflow === wf.name) : [];
  }
  // Jobs carry the worker's name. A waiting or retry-wait job has none, so it is only listed with no worker filter.
  if (params.worker) {
    const name = params.worker === "local" ? "This computer" : workerName(params.worker);
    items = name ? items.filter((j) => j.worker === name) : [];
  }
  if (from || to) items = items.filter((j) => onDay(j, from, to));
  return { items, filtered };
}

export function getJobs(params: JobsParams = {}): Promise<JobsPage> {
  return respond(() => {
    const counts = {
      all: 1440,
      waiting: 1284,
      running: 2,
      failed: 3,
      done: 142,
      skipped: 9,
    };
    const forced = getForcedState();
    if (forced === "empty") {
      return { counts: { ...counts, all: 0, waiting: 0, running: 0, failed: 0, done: 0, skipped: 0 }, items: [], next: null };
    }
    // The server never lists a stopped (cancelled) job: only its open panel can Retry it (internal/jobs/read.go).
    let items: Job[] = JOBS.filter((j) => j.state !== "cancelled");
    if (forced === "running") items = items.filter((j) => j.state === "running");
    // While the switch is off only the files still finishing are running; the other running jobs are over.
    const sw = workersSwitch();
    const over = new Set(sw.paused ? items.filter((j) => j.state === "running").slice(sw.finishing).map((j) => j.id) : []);
    items = items.filter((j) => !over.has(j.id));
    const r = filterBy(items, params);
    items = r.items;
    const filtered = r.filtered;
    // Counts follow the filters, not the state; with no filter they stay the draft's numbers.
    const base = filtered ? countsOf(items) : forced === "running" ? { ...counts, all: 2, waiting: 0, failed: 0, done: 0, skipped: 0 } : counts;
    const state = params.state ?? "all";
    if (state !== "all") items = items.filter((j) => j.state === state);
    return { counts: { ...base, all: base.all - (filtered ? 0 : over.size), running: base.running - (filtered ? 0 : over.size) }, items, next: null };
  });
}

// POST /api/v2/jobs/actions: {done, refused[{id, code, message}]}. Like the server, an id with no job is refused
// (job_not_found) and Move to top refuses a job that isn't waiting (not_movable). Cancel, retry and top change the job
// the way the server does.
export function runJobsAction(action: "retry" | "cancel" | "top", ids: string[]): Promise<JobsActionDone> {
  return respond(() => {
    const done: string[] = [];
    const refused: JobsActionDone["refused"] = [];
    for (const id of ids) {
      const i = JOBS.findIndex((j) => j.id === id);
      if (i < 0) {
        refused.push({ id, code: "job_not_found", message: "That job doesn't exist." });
        continue;
      }
      if (action === "top") {
        if (JOBS[i].state !== "waiting") {
          refused.push({ id, code: "not_movable", message: "Only a waiting job can be moved to the top." });
          continue;
        }
        // First in the claim order: ahead of every other waiting job.
        const [job] = JOBS.splice(i, 1);
        const first = JOBS.findIndex((j) => j.state === "waiting");
        JOBS.splice(first < 0 ? JOBS.length : first, 0, job);
      }
      if (action === "cancel") JOBS[i] = { ...JOBS[i], state: "cancelled", step: null, progress: null };
      if (action === "retry") {
        const job = JOBS[i];
        JOBS[i] = { ...job, state: "waiting", step: null, progress: null, startedAt: null, finishedAt: null, tookMs: null, result: { ...job.result, sizeAfter: null, outcome: null, failedStep: null, reason: null } };
      }
      done.push(id);
    }
    return { done, refused };
  });
}

export function scanAllLibraries(): Promise<ScanAllDone> {
  return respond(() => ({ ok: true as const }));
}

// Test the encoders on one worker (POST /api/v2/workers/{id}/capabilities/test): a run id; the result shows on the worker.
export function testEncoders(workerId: string): Promise<{ runId: string }> {
  return respond(() => startEncoderTest(workerId));
}

// The generic action behind a Needs attention row: it calls the method and path the server named, sending the
// body as JSON when there is one. Only the routes this mock knows answer; anything else fails with a sentence the
// row shows as it is. The encoder test answers with one result sentence; the other routes answer with nothing to show.
export function runAction(method: string, path: string, body?: unknown): Promise<{ line?: string }> {
  const enc = /^\/api\/v2\/workers\/([^/]+)\/capabilities\/test$/.exec(path);
  // The Dashboard row shows "Started." (the result shows on the worker), so the run id is not a line.
  if (method === "POST" && enc) return testEncoders(enc[1]).then(() => ({}));
  const share = /^\/api\/v2\/shares\/([^/]+)\/reconnect$/.exec(path);
  if (method === "POST" && share) {
    // The path carries the share's id; the library it belongs to is what reconnects.
    return reconnectShare(share[1]).then(() => ({}));
  }
  if (method === "POST" && path === "/api/v2/jobs/actions") {
    const b = body as { action?: unknown; ids?: unknown } | undefined;
    if (!b || b.action !== "retry" || !Array.isArray(b.ids) || b.ids.length === 0) {
      return Promise.reject(new ApiError("bad_request", "Pick the jobs to retry."));
    }
    return runJobsAction("retry", b.ids as string[]).then(actionOutcome);
  }
  return Promise.reject(new ApiError("unknown_action", "That action isn't available here."));
}

// GET /api/v2/jobs/{id}: the head, Summary, Steps, log, media and history of one job.
export function getJob(id: string): Promise<JobDetail> {
  return respond(() => {
    const job = JOBS.find((j) => j.id === id);
    if (!job) throw new ApiError("job_not_found", "That job doesn't exist.");
    return jobDetail(job);
  });
}

// GET /api/v2/jobs/{id}/on-disk: the final path as it is now. A put-back job's original is in place; a replaced job's
// converted file is there. A job that never replaced a file answers 409 not_replace.
export function getOnDisk(id: string): Promise<OnDisk> {
  return respond(() => {
    const job = JOBS.find((j) => j.id === id);
    if (!job) throw new ApiError("job_not_found", "That job doesn't exist.");
    const replaced = job.result.sizeAfter != null && (job.result.outcome === "smaller" || job.result.outcome === "bigger_kept");
    if (job.putBack == null && !replaced) throw new ApiError("not_replace", "This job didn't replace a file.");
    const put = job.putBack != null;
    return {
      checkedAt: new Date().toISOString(),
      path: `/media/${job.library.toLowerCase()}/${job.file}`,
      exists: true,
      sizeBytes: put ? job.result.sizeBefore : job.result.sizeAfter,
      modifiedAt: job.finishedAt,
      video: put ? { codec: "h264", width: 1920, height: 1080 } : { codec: "hevc", width: 1440, height: 720 },
      matches: put ? "original" : "result",
    };
  });
}

// GET /api/v2/jobs/{id}/events: the job log as flat events, oldest first. Derived from the job's logged steps: run start,
// every step's start (at plan time, as the server writes them), then each step's lines with their stepIndex, then the
// step ends and the run end.
// The mock keeps one attempt's events per job, so the attempt number is accepted and ignored.
export function getJobEvents(id: string, _attempt?: number): Promise<LogEvent[]> {
  return respond(() => {
    const job = JOBS.find((j) => j.id === id);
    if (!job) throw new ApiError("job_not_found", "That job doesn't exist.");
    const d = jobDetail(job);
    const out: LogEvent[] = [];
    let seq = 0;
    // A line that belongs to a step carries its stepIndex; run-level lines carry none.
    const push = (ts: string, level: LogEvent["level"], kind: LogEvent["kind"], message: string, stepIndex?: number) =>
      out.push({ seq: ++seq, ts, level, kind, source: job.worker, message, jobId: id, libraryId: null, workerId: null, ...(stepIndex ? { stepIndex } : {}) });
    const logs = d.logs ?? [];
    const first = logs[0]?.lines[0]?.time ?? job.startedAt ?? job.queuedAt ?? "";
    const last = logs[logs.length - 1]?.lines.at(-1)?.time ?? job.finishedAt ?? first;
    if (logs.length) push(first, "info", "run_start", `Run started for ${job.file}`);
    // As the server writes them: every step_start is at plan time, before any step runs, so a line's step is its stepIndex.
    for (const s of logs) push(s.lines[0]?.time ?? first, "info", "step_start", `${s.index}. ${s.name}`, s.index);
    for (const s of logs) for (const l of s.lines) push(l.time, l.level === "detail" ? "info" : l.level, "note", l.text, s.index);
    for (const s of logs) push(s.lines.at(-1)?.time ?? s.lines[0]?.time ?? first, "info", "step_end", `${s.index}. ${s.name}`, s.index);
    if (logs.length) push(last, job.state === "failed" ? "error" : "info", "run_end", `Run ${job.state}`);
    return out;
  });
}

// GET /api/v2/jobs/{id}/history: the job's history lines, oldest first.
export function getJobHistory(id: string): Promise<HistoryLine[]> {
  return respond(() => {
    const job = JOBS.find((j) => j.id === id);
    if (!job) throw new ApiError("job_not_found", "That job doesn't exist.");
    return jobDetail(job).history;
  });
}

// GET /api/v2/jobs/{id}/neighbours?state=&library=…: the ids before and after this one in the list behind the panel,
// with the list's filters (the same rules as the list).
export function getJobNeighbours(id: string, state?: string, f: JobFilters = {}): Promise<JobNeighbours> {
  return respond(() => {
    const shown = filterBy(JOBS.filter((j) => j.state !== "cancelled"), f).items;
    const list = state && state !== "all" ? shown.filter((j) => j.state === state) : shown;
    const i = list.findIndex((j) => j.id === id);
    return { prev: i > 0 ? list[i - 1].id : null, next: i >= 0 && i < list.length - 1 ? list[i + 1].id : null };
  });
}

// POST /api/v2/jobs/{id}/convert-again: a finished job (done or skipped) runs again as the SAME job with a new attempt,
// and the answer is that job's detail, so the panel stays on it (page 03). Refusals use the server's sentences.
export function convertAgain(id: string): Promise<JobDetail> {
  return respond(() => {
    const i = JOBS.findIndex((j) => j.id === id);
    if (i < 0) throw new ApiError("job_not_found", "That job doesn't exist.");
    const job = JOBS[i];
    if (job.state === "failed") throw new ApiError("not_runnable", "This job did not finish. Use Retry.");
    if (job.state === "running") throw new ApiError("not_runnable", "This job is running now.");
    if (job.state !== "done" && job.state !== "skipped") throw new ApiError("not_runnable", "This job has not finished yet.");
    JOBS[i] = {
      ...job,
      state: "waiting",
      step: null,
      progress: null,
      queuedAt: new Date().toISOString(),
      startedAt: null,
      finishedAt: null,
      tookMs: null,
      result: { ...job.result, sizeAfter: null, outcome: null, failedStep: null, reason: null },
    };
    return jobDetail(JOBS[i]);
  });
}
