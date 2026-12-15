// Shared by the Job log (page 03) and the System log (page 12): the level words, copying and saving text.
import type { Job, JobDetail, JobState, JobStep, LogCounts, LogEvent, LogLine, LogPage, LogParams, LogStep, StepOutcome } from "../api/types.ts";
import { PUT_BACK_TEXT, originalText, putBackSizesText, sizeText } from "../format/job.ts";
import { clock } from "../format/time.ts";

export type LogLevelName = "info" | "warn" | "error" | "detail";

export const LEVEL_LABEL: Record<LogLevelName, string> = { info: "INFO", warn: "WARN", error: "ERROR", detail: "DETAIL" };

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

// Saves text as a .txt file; both logs' downloads use it.
export function saveText(name: string, text: string): void {
  const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

// The Job log's steps, built from the job's events (GET /jobs/{id}/events). The server writes every step_start at plan
// time, so a step_start only says a step was planned. How many steps are reached: up to and including a step marked
// 'failed'; else, while the job runs, up to the step running now: the first step without a step_end (the server marks
// every step 'running' while the job runs, so the outcome cannot say which); else every step that got a step_start.
// A line with a stepIndex goes to that step; a line with none goes to the block it arrives in, capped at the last
// reached step, so nothing unnumbered lands past a failure.
// A line numbered for a step that is not listed, or past the last reached one, is left out of the blocks: that
// step never ran.
// A job-level decision holds a step's decision slot until the step's own decision arrives; then it moves into the lines
// at its own time. A job-level decision that comes after the step's own becomes an info line.
export function logsFromEvents(steps: JobStep[], events: LogEvent[]): LogStep[] {
  if (steps.length === 0 || !events.some((e) => e.kind === "step_start")) return [];
  const out: LogStep[] = steps.map((s) => ({ ...s, decision: "", command: null, values: [], lines: [] }));
  const failedAt = steps.findIndex((s) => s.outcome === "failed");
  const posOf = (e: LogEvent) => (e.stepIndex ? out.findIndex((s) => s.index === e.stepIndex) : -1);
  const started = Math.min(events.filter((e) => e.kind === "step_start").length, steps.length);
  let reached = started;
  if (failedAt >= 0) reached = failedAt + 1;
  else if (steps.some((s) => s.outcome === "running")) {
    reached = Math.min(events.filter((e) => e.kind === "step_end").length + 1, steps.length);
  }
  if (reached === 0) return [];
  const last = reached - 1;
  // A job-level decision that took a step's decision slot, until the step's own decision replaces it.
  const held: ({ ts: string; text: string } | undefined)[] = out.map(() => undefined);
  let block = -1; // becomes 0 at the first step_start
  for (const e of events) {
    if (e.kind === "step_start") {
      block += 1;
      continue;
    }
    if (e.kind === "step_end") continue;
    const byIndex = posOf(e);
    // A numbered line whose step is not listed (the server omits unstarted steps) or is past the last reached step stays
    // out of the blocks: that step never ran. It must not fall into the block it arrives in.
    if (e.stepIndex && (byIndex < 0 || byIndex > last)) continue;
    const at = Math.min(byIndex >= 0 ? byIndex : Math.max(block, 0), last);
    const step = out[at];
    if (e.kind === "decision") {
      if (!e.message) continue;
      if (byIndex >= 0) {
        const h = held[at];
        if (h) {
          const info: LogLine = { time: h.ts, level: "info", text: h.text };
          const before = step.lines.findIndex((l) => l.time > h.ts);
          step.lines.splice(before < 0 ? step.lines.length : before, 0, info);
          held[at] = undefined;
        }
        step.decision = e.message;
      } else if (!step.decision) {
        step.decision = e.message;
        held[at] = { ts: e.ts, text: e.message };
      } else step.lines.push({ time: e.ts, level: "info", text: e.message });
      continue;
    }
    if (e.kind === "command") {
      if (e.message) step.command = e.message;
      continue;
    }
    if (!e.message) continue;
    const level: LogLine["level"] = e.level === "warn" || e.level === "error" ? e.level : "info";
    step.lines.push({ time: e.ts, level, text: e.message });
  }
  return out.slice(0, reached);
}

// The live lines the page adds. The server folds a repeated line into the newest row (its seq moves up, and its repeat says
// how many times and from when). A folded line that matches a line already shown replaces that line, so it shows once.
// The time a line covers: a fold's run, or the one line's moment. A fold read through a shorter or longer window gets a
// different firstAt, but it always overlaps the same run, so overlap is what identifies a fold.
const span = (l: LogEvent) => ({ from: Date.parse(l.repeat?.firstAt ?? l.ts), to: Date.parse(l.repeat?.lastAt ?? l.ts) });

export function addLiveLine(lines: LogEvent[], e: LogEvent): LogEvent[] {
  if (e.repeat) {
    const mine = { from: Date.parse(e.repeat.firstAt), to: Date.parse(e.repeat.lastAt) };
    const at = lines.findIndex((l) => {
      const theirs = span(l);
      return l.seq !== e.seq && l.message === e.message && l.source === e.source && theirs.from <= mine.to && mine.from <= theirs.to;
    });
    // A late live fold of the same run is older than a fold the page already holds: the newer one stays.
    if (at >= 0) return lines[at].seq > e.seq ? lines : lines.map((l, i) => (i === at ? e : l));
  }
  return [...lines, e];
}

// What the page shows: the loaded lines, with the live lines folded in (a fold of a loaded line replaces it).
// A reload already has the live lines it was taken after, so a live line whose seq the page has is not added again.
// Oldest first by seq: after a resync the page's reloaded lines and the live lines since it opened interleave otherwise
// (a fold row carries its newest seq, so the sort is safe).
export function showLines(loaded: LogEvent[], live: LogEvent[]): LogEvent[] {
  const merged = live.reduce((acc, e) => (acc.some((l) => l.seq === e.seq) ? acc : addLiveLine(acc, e)), loaded);
  return [...merged].sort((a, b) => a.seq - b.seq);
}

// The level badges: the server's counts for this filter. The live lines are not added to them: a count the server gave
// already includes the lines the page has seen, so adding the live ones counts them twice.
export function levelBadges(server: LogCounts, _live: LogEvent[]): LogCounts {
  return server;
}

// The cursor after an older page: the server's nextBefore. It is set only when the raw page was full, so a page that folds
// short still has its cursor. The page must not page by its first row's seq: a folded row's seq is its newest line.
export function olderCursorAfter(page: LogPage): number | null {
  return page.nextBefore ?? null;
}

// The cursor the next older page starts before: the last older page's, or the first page's when no older page is loaded yet.
export function pagingCursor(olderCursor: number | null | undefined, firstPageNextBefore: number | undefined): number | null {
  return olderCursor !== undefined ? olderCursor : (firstPageNextBefore ?? null);
}

// The Load older button: there may be older lines (the last load was not empty), and the list has lines to hang it on.
export function showLoadOlder(hasMore: boolean, shownCount: number): boolean {
  return hasMore && shownCount > 0;
}

// Follow scrolls to the bottom when the view is following and either a new line arrived at the end, or following was just
// turned on (or un-paused): the newest line may not have changed then, but the view must still go to it.
export function followsBottom(prevNewest: number | undefined, newest: number | undefined, follow: boolean, paused: boolean, wasOn: boolean): boolean {
  return follow && !paused && (newest !== prevNewest || !wasOn);
}

// The Follow button while paused: how many lines arrived since the page was scrolled up.
export function pausedLabel(newLines: number): string {
  if (newLines <= 0) return "Paused · jump to newest";
  return `Paused · ${newLines} new ${newLines === 1 ? "line" : "lines"}`;
}

// The scrollTop that keeps the same distance from the bottom after lines are added above.
export function keptScrollTop(scrollHeight: number, distanceFromBottom: number): number {
  return scrollHeight - distanceFromBottom;
}

// The counts the badges show: the live read while there is one, else the last load's, else zeros.
export function shownCounts(live: LogCounts | null | undefined, load: LogCounts | null | undefined): LogCounts {
  return live ?? load ?? { info: 0, warn: 0, error: 0 };
}

// Reads the counts every poll while Follow is on. A read still in flight when it is stopped is dropped: a late answer
// would otherwise set the counts of a filter the page has left. Returns the stop.
export function startCountReads(
  read: () => Promise<LogCounts>,
  set: (c: LogCounts) => void,
  every = 4_000,
  schedule: (fn: () => void, ms: number) => unknown = (fn, ms) => setInterval(fn, ms),
  clear: (t: unknown) => void = (t) => clearInterval(t as ReturnType<typeof setInterval>),
): () => void {
  let stopped = false;
  const t = schedule(() => {
    read().then((c) => {
      if (!stopped) set(c);
    }, () => {});
  }, every);
  return () => {
    stopped = true;
    clear(t);
  };
}

// A line the live stream adds is shown only if it matches the filters on screen (the same rules as the server's filter).
export function matches(e: LogEvent, p: LogParams): boolean {
  if (e.level === "debug" && !p.detail) return false;
  if (p.since != null && e.seq <= p.since) return false;
  if (p.level && e.level !== p.level) return false;
  if (p.source && e.source !== p.source) return false;
  if (p.library && e.libraryId !== p.library) return false;
  if (p.worker && e.workerId !== p.worker) return false;
  if (p.q && !e.message.toLowerCase().includes(p.q.toLowerCase())) return false;
  const t = Date.parse(e.ts);
  if (p.from && t < Date.parse(p.from)) return false;
  if (p.to && t > Date.parse(p.to)) return false;
  return true;
}

// When a folded line happened: one time when the first and last are in the same minute ("at 19:46"), else a range.
export function repeatWhen(firstAt: string, lastAt: string): string {
  const a = clock(firstAt);
  const b = clock(lastAt);
  return a === b ? `at ${a}` : `${a} to ${b}`;
}

// The job panel as text: Copy all and the .txt download (logging.md §6.3, slices/15-rebuild/job-log-gaps.md). One pure
// function of the detail the page has; no new wire field. Body times are UTC, as LogLine.time is.
const pad = (n: number) => String(n).padStart(2, "0");
const utcClock = (iso: string) => new Date(iso).toISOString().slice(11, 23);
const utcSecond = (iso: string) => new Date(iso).toISOString().slice(11, 19);
const utcStamp = (iso: string) => `${new Date(iso).toISOString().slice(0, 19).replace("T", " ")} UTC`;
const localClock = (iso: string) => {
  const d = new Date(iso);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
};
const localDate = (iso: string) => {
  const d = new Date(iso);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
};
const NO_TIME = "--:--:--.---";
const LEVEL3: Record<LogLine["level"], string> = { info: "INFO", detail: "INFO", warn: "WARN", error: "ERROR" };
const STEP_WORD: Record<StepOutcome, string> = { done: "Done", nothing: "Nothing to do", failed: "Failed", running: "Running", skipped: "Skipped", waiting: "Waiting" };
const RESULT_WORD: Record<string, string> = { smaller: "Smaller", bigger_kept: "Bigger, original kept", bigger_replaced: "Replaced, bigger (you chose to replace anyway)", failed: "Failed", skipped: "Skipped", skip: "Skipped" };
const STATE_WORD: Record<JobState, string> = { waiting: "Waiting", running: "Running", done: "Done", failed: "Failed", skipped: "Skipped", cancelled: "Cancelled" };
// A line whose text is exactly a result code reads as its word (the code is never printed as a line).
const shownText = (text: string) => (Object.prototype.hasOwnProperty.call(RESULT_WORD, text) ? RESULT_WORD[text] : text);
const label = (name: string, value: string) => `${`${name}:`.padEnd(12)}${value}`;

// "4 min 12 s"; 0 is "0 s"; null is "—".
export function tookText(ms: number | null): string {
  if (ms == null) return "—";
  const s = Math.round(ms / 1000);
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}

// The outcome's word when the server's code is one we name; otherwise the job's state's word (Running only while it runs).
function resultText(job: Job): string {
  if (job.putBack) return PUT_BACK_TEXT;
  const code = job.result.outcome;
  // A run that replaced nothing (saved beside the original, or a re-run): the header says so, as the job line does.
  const left = job.result.originalLeftInPlace && (code === "smaller" || code === "bigger_replaced") ? `${code === "smaller" ? "Smaller" : "Bigger"}, original left in place` : undefined;
  const word = left ?? (code != null && Object.prototype.hasOwnProperty.call(RESULT_WORD, code) ? RESULT_WORD[code] : undefined) ?? STATE_WORD[job.state];
  const n = job.result.warnings;
  return n > 0 ? `${word} (${n} warning${n === 1 ? "" : "s"})` : word;
}

function sizesText(d: JobDetail): string {
  const before = d.sizeBeforeBytes;
  const after = d.sizeAfterBytes;
  if (d.putBack) return putBackSizesText(before, after);
  if (after == null) return `${sizeText(before)} → —`;
  const pct = before > 0 ? ` (${Math.round(Math.abs(1 - after / before) * 100)}% ${after < before ? "smaller" : "bigger"})` : "";
  return `${sizeText(before)} → ${sizeText(after)}${pct}`;
}

// The first line's time stands for the decision and command, which carry no time of their own.
function stepBody(s: LogStep, startFallback: string): string[] {
  const t = s.lines[0] ? utcClock(s.lines[0].time) : startFallback;
  return [
    ...(s.decision ? [`${t} INFO ${s.decision}`] : []),
    ...(s.command ? [`${t} INFO $ ${s.command}`] : []),
    ...s.lines.map((l) => `${utcClock(l.time)} ${LEVEL3[l.level]} ${shownText(l.text)}`),
  ];
}

export function logText(d: JobDetail): string {
  const startFallback = d.startedAt ? utcClock(d.startedAt) : NO_TIME;
  const header = [
    label("File", d.job.file),
    label("Path", d.path),
    label("Library", d.job.library),
    label("Workflow", d.job.workflow),
    label("Worker", d.job.worker),
    label("Attempt", String(d.attempt)),
    label("Result", resultText(d.job)),
    label("Started", d.startedAt ? `${utcStamp(d.startedAt)} (${localClock(d.startedAt)} local)` : "—"),
    label("Finished", d.finishedAt ? `${utcStamp(d.finishedAt)} (${localClock(d.finishedAt)} local)` : "—"),
    label("Took", tookText(d.tookMs)),
    label("Size", sizesText(d)),
    label("Output", d.outputPath ?? "—"),
    label("Original", originalText(d.original)),
  ].join("\n");
  const steps = d.logs
    ? d.logs
        .map((s) => [`== Step ${s.index}: ${s.name} · ${tookText(s.durationMs)} · ${STEP_WORD[s.outcome]} ==`, ...stepBody(s, startFallback)].join("\n"))
        .join("\n\n")
    : "The detailed log is no longer kept.";
  const failedStep = d.failure ? d.steps.find((st) => st.name === d.failure?.step) : undefined;
  const failure = d.failure
    ? [
        label("Failed at", failedStep ? `Step ${failedStep.index} · ${failedStep.name}` : d.failure.step),
        label("Reason", d.failure.reason),
        label("Next", d.failure.nextAction),
      ].join("\n")
    : null;
  const history = ["== History ==", ...d.history.map((h) => `${utcSecond(h.time)} ${LEVEL3[h.level]} ${shownText(h.text)}`)].join("\n");
  const table = [
    "== Steps ==",
    `${"N".padEnd(3)}${"Step".padEnd(20)}${"Took".padEnd(14)}${"Outcome".padEnd(16)}Warnings`,
    ...d.steps.map((st) => {
      const block = d.logs?.find((l) => l.index === st.index);
      const warnings = block ? block.lines.filter((l) => l.level === "warn" || l.level === "error").length : "—";
      return `${String(st.index).padEnd(3)}${st.name.padEnd(20)}${tookText(st.durationMs).padEnd(14)}${STEP_WORD[st.outcome].padEnd(16)}${warnings}`;
    }),
  ].join("\n");
  return [header, steps, ...(failure ? [failure] : []), history, table].join("\n\n") + "\n";
}

// The file part as printable ASCII: accents folded (Amélie -> Amelie), any other character becomes '_' (日本 -> __).
const asciiName = (name: string) => name.normalize("NFD").replace(/[\u0300-\u036f]/g, "").replace(/[^\x20-\x7e]/g, "_");

// The .txt's name, in ASCII (a non-ASCII name downloads as "download" in Chromium): <file>-<local date started>-log.txt.
export function logFileName(d: JobDetail): string {
  const file = asciiName(d.job.file);
  return d.startedAt ? `${file}-${localDate(d.startedAt)}-log.txt` : `${file}-log.txt`;
}
