// The Job log's steps built from the events: the nth step_start..step_end block is steps[n-1].
import assert from "node:assert/strict";
import { test } from "node:test";
import type { JobDetail, JobStep, LogEvent, LogKind, LogLevel } from "../api/types.ts";
import { JOBS } from "../api/fixtures/jobs.ts";
import { getJob } from "../api/mock.ts";
import { logFileName, logText, tookText, addLiveLine, followsBottom, keptScrollTop, levelBadges, logsFromEvents, matches, olderCursorAfter, pagingCursor, repeatWhen, shownCounts, showLines, showLoadOlder, startCountReads } from "./logParts.ts";
import { readFileSync } from "node:fs";

const steps: JobStep[] = [
  { index: 1, name: "Video", outcome: "done", durationMs: 0 },
  { index: 2, name: "Audio", outcome: "done", durationMs: 0 },
  { index: 3, name: "Save", outcome: "done", durationMs: 0 },
];

let seq = 0;
function ev(kind: LogKind, message: string, level: LogLevel = "info"): LogEvent {
  seq += 1;
  return {
    seq,
    ts: `2026-01-01T00:00:${String(seq).padStart(2, "0")}.000Z`,
    level,
    kind,
    source: "",
    message,
    jobId: "1",
    libraryId: "1",
    workerId: "local",
  };
}

// The shape of a real run (made-up names): lines before the first step, three step blocks, lines after the last.
function runEvents(): LogEvent[] {
  seq = 0;
  return [
    ev("queued", "queued"),
    ev("picked", "picked"),
    ev("run_start", "Starting sample.mp4"),
    ev("probe", ""),
    ev("step_start", ""),
    ev("decision", "Decision one"),
    ev("step_end", "Decision one"),
    ev("step_start", ""),
    ev("decision", "Decision two"),
    ev("step_end", "Decision two"),
    ev("step_start", ""),
    ev("decision", "Decision three"),
    ev("step_end", "Decision three"),
    ev("command", "example-encoder -i in -o out"),
    ev("size", ""),
    ev("move", "sample-out.mkv"),
    ev("probe", ""),
    ev("run_end", "Done"),
    ev("note", "smaller"),
  ];
}

test("each block goes to its step; the decision and command attach to it", () => {
  const out = logsFromEvents(steps, runEvents());
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio", "Save"]);
  assert.deepEqual(out.map((s) => s.decision), ["Decision one", "Decision two", "Decision three"]);
  assert.equal(out[0].command, null);
  assert.equal(out[2].command, "example-encoder -i in -o out");
});

test("lines before the first step go to step 1; lines after the last step go to the last step", () => {
  const out = logsFromEvents(steps, runEvents());
  assert.deepEqual(out[0].lines.map((l) => l.text), ["queued", "picked", "Starting sample.mp4"]);
  assert.deepEqual(out[1].lines.map((l) => l.text), []);
  assert.deepEqual(out[2].lines.map((l) => l.text), ["sample-out.mkv", "Done", "smaller"]);
});

test("step markers and empty messages are not lines; decision and command are not lines", () => {
  const texts = logsFromEvents(steps, runEvents()).flatMap((s) => s.lines.map((l) => l.text));
  for (const gone of ["Decision one", "Decision two", "Decision three", "example-encoder -i in -o out"]) {
    assert.ok(!texts.includes(gone), `${gone} should not be a line`);
  }
  assert.equal(texts.includes(""), false);
});

test("warn and error keep their level; debug shows as info", () => {
  const warn = ev("warning", "Slow disk", "warn");
  const events = [ev("step_start", ""), warn, ev("error", "Failed once", "error"), ev("note", "Quiet", "debug")];
  const lines = logsFromEvents(steps, events)[0].lines;
  assert.deepEqual(lines.map((l) => l.level), ["warn", "error", "info"]);
  assert.equal(lines[0].time, warn.ts);
});

test("no steps gives no log steps", () => {
  assert.deepEqual(logsFromEvents([], runEvents()), []);
});

test("more step blocks than steps: the extra lines stay on the last step", () => {
  const events = [ev("step_start", ""), ev("step_end", ""), ev("step_start", ""), ev("step_end", ""), ev("step_start", ""), ev("step_end", ""), ev("step_start", ""), ev("note", "extra")];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out[2].lines.map((l) => l.text), ["extra"]);
});

test("an empty decision or command does not replace an earlier one", () => {
  const events = [ev("step_start", ""), ev("decision", "First"), ev("decision", ""), ev("command", "run it"), ev("command", "")];
  const out = logsFromEvents(steps, events);
  assert.equal(out[0].decision, "First");
  assert.equal(out[0].command, "run it");
});

test("only queued and picked: no steps reached, so none come back", () => {
  const events = [ev("queued", "queued"), ev("picked", "picked")];
  assert.deepEqual(logsFromEvents(steps, events), []);
});

// The server marks the failed step and the steps after it: the outcomes say how far the run got.
const failedSteps: JobStep[] = [
  { ...steps[0], outcome: "failed" },
  { ...steps[1], outcome: "skipped" },
  { ...steps[2], outcome: "skipped" },
];

// The server's shape after the workshop change: an unstarted step is left out of the list, so a running job lists only
// Video while the events still carry the plan-time Audio and Save decisions.
test("QA job6, running with only Video listed: Video alone, no Audio or Save decision", () => {
  const onlyVideo: JobStep[] = [{ ...steps[0], outcome: "running" }];
  const out = logsFromEvents(onlyVideo, qaStart());
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.equal(out[0].decision, "Converting to HEVC (the file is H.264)");
  assert.ok(!JSON.stringify(out).includes("Audio copied as is"));
  assert.ok(!JSON.stringify(out).includes("Saving next"));
});

// A retried job: the server returns only the current attempt's events (?attempt=N), so attempt 1's step ends and lines are
// never sent. Attempt 2 shows its own lines, and Video alone while it runs.
test("a retried job, attempt 2 only: its own lines show, Video alone while it runs, no attempt 1 lines", () => {
  const attempt2 = [
    ev("run_start", "Retry 2 of Long.Kill.2026.mkv"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("decision", "Converting to HEVC (the file is H.264)"), 1),
    indexed(ev("decision", "Audio copied as is"), 2),
    indexed(ev("decision", "Saving next to the original as MKV"), 3),
    indexed(ev("note", "Encoding on the processor (libx265)."), 1),
  ];
  const onlyVideo: JobStep[] = [{ ...steps[0], outcome: "running" }];
  const out = logsFromEvents(onlyVideo, attempt2);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.deepEqual(out[0].lines.map((l) => l.text), ["Retry 2 of Long.Kill.2026.mkv", "Encoding on the processor (libx265)."]);
  assert.equal(out[0].decision, "Converting to HEVC (the file is H.264)");
  assert.ok(!JSON.stringify(out).includes("Audio copied"));
});

test("a run that failed in step 1 of 3 shows step 1 alone, with its lines after the failure (plan-time step starts)", () => {
  // The server's real order: every step_start is written at plan time; the lines carry their stepIndex.
  const events = [
    ev("queued", "queued"),
    ev("run_start", "Starting sample.mp4"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("decision", "Decision one"), 1),
    indexed(ev("error", "Could not read the video", "error"), 1),
    indexed(ev("note", "Check the file and try again"), 1),
    ev("run_end", "Run failed"),
  ];
  const out = logsFromEvents(failedSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.deepEqual(out[0].lines.map((l) => l.text), ["queued", "Starting sample.mp4", "Could not read the video", "Check the file and try again", "Run failed"]);
  assert.equal(out[0].decision, "Decision one");
});

test("a numbered line for a step the failure never reached stays out of the step blocks (Save under a failed Video)", () => {
  // The live finding: the save decision is numbered for step 3 and arrives at the job's start; the run failed in Video.
  const events = [
    ev("queued", "queued"),
    ev("run_start", "Starting sample.mp4"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("decision", "Decision one"), 1),
    indexed(ev("decision", "Saving next to the original as MKV"), 3),
    indexed(ev("error", "Could not read the video", "error"), 1),
    ev("run_end", "Run failed"),
  ];
  const out = logsFromEvents(failedSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.equal(out[0].decision, "Decision one", "the unreached save decision does not take Video's decision slot");
  assert.deepEqual(out[0].lines.map((l) => l.text), ["queued", "Starting sample.mp4", "Could not read the video", "Run failed"]);
});

test("a running job whose steps 1 and 2 have ended keeps the numbered line on step 3 (the step running now)", () => {
  const runningSteps: JobStep[] = [
    { ...steps[0], outcome: "done" },
    { ...steps[1], outcome: "done" },
    { ...steps[2], outcome: "running" },
  ];
  const events = [
    ev("run_start", "Starting sample.mp4"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_end", ""),
    ev("step_end", ""),
    indexed(ev("decision", "Decision one"), 1),
    indexed(ev("decision", "Saving next to the original as MKV"), 3),
  ];
  const out = logsFromEvents(runningSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio", "Save"]);
  assert.equal(out[2].decision, "Saving next to the original as MKV");
});

test("a full run with lines on steps 1 and 3 reaches all three steps (step 2 has no lines of its own)", () => {
  const events = [
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("note", "video done"), 1),
    indexed(ev("note", "saved"), 3),
    ev("run_end", "Done"),
  ];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio", "Save"]);
  assert.deepEqual(out.map((s) => s.lines.map((l) => l.text)), [["video done"], [], ["saved", "Done"]]);
});

test("an old job with a single step_start keeps today's rule: its block is the one step", () => {
  const events = [ev("run_start", "Starting"), ev("step_start", ""), ev("note", "one"), ev("run_end", "Done")];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.deepEqual(out[0].lines.map((l) => l.text), ["Starting", "one", "Done"]);
});

// Follow: a folded repeat replaces the line it folds, so the page shows it once.
const liveEv = (seq: number, ts: string, message: string, repeat?: { count: number; firstAt: string; lastAt: string }) =>
  ({ seq, ts, level: "info", kind: "note", source: "Scanner", message, jobId: null, libraryId: null, workerId: null, ...(repeat ? { repeat } : {}) }) as LogEvent;

test("a folded repeat replaces the line it folds (same message, the first time) instead of adding a second", () => {
  const first = liveEv(3, "2026-11-28T07:00:00Z", "sign-in refused");
  const folded = liveEv(4, "2026-11-28T07:00:09Z", "sign-in refused", { count: 2, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:09Z" });
  const out = addLiveLine([first], folded);
  assert.equal(out.length, 1);
  assert.equal(out[0].seq, 4);
  assert.equal(out[0].repeat?.count, 2);
});

test("a new line, or one with no repeat, is added after the lines shown", () => {
  const a = liveEv(1, "2026-11-28T07:00:00Z", "one");
  const b = liveEv(2, "2026-11-28T07:00:01Z", "two");
  assert.deepEqual(addLiveLine([a], b).map((l) => l.seq), [1, 2]);
  const other = liveEv(5, "2026-11-28T07:00:05Z", "sign-in refused", { count: 2, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:05Z" });
  assert.deepEqual(addLiveLine([a], other).map((l) => l.seq), [1, 5], "a repeat of a different line is added");
});

test("the page adds live lines with the helper, so a fold replaces its line", () => {
  const page = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  assert.match(page, /setLive\(\(l\) => addLiveLine\(l, e\)\)/);
});

test("a fold of a line from the initial load replaces that line on the page, not a second copy", () => {
  const loaded = [liveEv(2, "2026-11-28T06:59:00Z", "scan started"), liveEv(3, "2026-11-28T07:00:00Z", "sign-in refused")];
  const fold = liveEv(4, "2026-11-28T07:00:09Z", "sign-in refused", { count: 2, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:09Z" });
  const shown = showLines(loaded, [fold]);
  assert.deepEqual(shown.map((l) => l.seq), [2, 4]);
  assert.equal(shown[1].repeat?.count, 2);
});

test("after a resync, the reloaded lines and the live lines since the page opened stay in seq order", () => {
  const page = [201, 202, 203].map((n) => liveEv(n, `2026-11-28T07:0${n % 10}:00Z`, `line ${n}`));
  const older = [161, 162, 202].map((n) => liveEv(n, `2026-11-28T06:5${n % 10}:00Z`, `line ${n}`));
  const shown = showLines(page, older).map((l) => l.seq);
  assert.deepEqual(shown, [161, 162, 201, 202, 203]);
});

test("a reload that already has the live lines does not add them again (Follow on, refresh)", () => {
  const a = liveEv(1, "2026-11-28T07:00:00Z", "one");
  const b = liveEv(2, "2026-11-28T07:00:01Z", "two");
  const c = liveEv(3, "2026-11-28T07:00:02Z", "three");
  const reloaded = [a, b, c];
  assert.deepEqual(showLines(reloaded, [b, c]), reloaded);
});

test("a later fold over a row that is already folded replaces that row, not a second copy", () => {
  // The server answers a folded line as one row (seq 4, count 2); the page holds only that row.
  const folded = liveEv(4, "2026-11-28T07:00:09Z", "sign-in refused", { count: 2, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:09Z" });
  const again = liveEv(5, "2026-11-28T07:00:12Z", "sign-in refused", { count: 3, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:12Z" });
  const shown = showLines([folded], [again]);
  assert.equal(shown.length, 1);
  assert.equal(shown[0].seq, 5);
  assert.equal(shown[0].repeat?.count, 3);
});

test("the system log page builds its lines with showLines (a source check)", async () => {
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  assert.match(src, /showLines\(loaded, live\)/);
});

test("an older live fold does not replace a newer fold the page already holds", () => {
  // A reload holds the fold at seq 6 (count 4); a late live fold of the same run is seq 5 (count 3) and must not win.
  const newer = liveEv(6, "2026-11-28T07:00:15Z", "sign-in refused", { count: 4, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:15Z" });
  const older = liveEv(5, "2026-11-28T07:00:12Z", "sign-in refused", { count: 3, firstAt: "2026-11-28T07:00:00Z", lastAt: "2026-11-28T07:00:12Z" });
  assert.deepEqual(showLines([newer], [older]), [newer]);
});

test("a run longer than the poll window holds one row across polls (base page 20, Follow polls 50)", () => {
  // 60 identical refusals, one per second. The base page is the newest 20 (a fold of seq 60, count 20); each poll reads the
  // newest 50, so its fold's firstAt slides with every poll. The page must still show one row for the run.
  const at = (k: number) => new Date(Date.UTC(2026, 10, 28, 7, 0, 0) + k * 1000).toISOString();
  const run = (seq: number, count: number) => liveEv(seq, at(seq), "sign-in refused", { count, firstAt: at(seq - count + 1), lastAt: at(seq) });
  let shown = [run(60, 20)];
  for (let n = 61; n <= 64; n++) shown = showLines(shown, [run(n, 50)]);
  assert.equal(shown.length, 1);
  assert.equal(shown[0].seq, 64);
  assert.equal(shown[0].repeat?.count, 50);
});

test("the level badges are the server's counts: live lines are not added on top", () => {
  const server = { info: 40, warn: 4, error: 1 };
  const warn = { ...liveEv(9, "2026-11-28T07:00:09Z", "sign-in refused"), level: "warn" } as LogEvent;
  const folded = { ...liveEv(10, "2026-11-28T07:00:19Z", "sign-in refused", { count: 3, firstAt: "2026-11-28T07:00:09Z", lastAt: "2026-11-28T07:00:19Z" }), level: "warn" } as LogEvent;
  assert.deepEqual(levelBadges(server, [warn, folded]), server);
  assert.deepEqual(levelBadges(server, []), server);
});

test("paging older lines follows the server's cursor and reaches every distinct line once", () => {
  // A fake server with the server's rules: a page is the newest `limit` raw lines before `before`, folded (a run of the same
  // line is one row whose seq is its newest raw line), with nextBefore set only when the raw page was full.
  type Raw = { seq: number; message: string };
  const raw: Raw[] = [];
  for (let s = 1; s <= 10; s++) raw.push({ seq: s, message: `line ${s}` });
  for (let s = 11; s <= 40; s++) raw.push({ seq: s, message: "sign-in refused" });
  const LIMIT = 20;
  const serve = (before?: number): LogPage => {
    const hit = raw.filter((r) => before == null || r.seq < before);
    const page = hit.slice(-LIMIT);
    const rows: LogEvent[] = [];
    for (const r of page) {
      const last = rows[rows.length - 1];
      if (last && last.message === r.message && r.message === "sign-in refused") {
        rows[rows.length - 1] = { ...last, seq: r.seq, repeat: { count: (last.repeat?.count ?? 1) + 1, firstAt: last.repeat?.firstAt ?? "", lastAt: "" } } as LogEvent;
      } else {
        rows.push({ ...liveEv(r.seq, "2026-11-28T07:00:00Z", r.message) });
      }
    }
    const full = page.length === LIMIT;
    return { items: rows, counts: { info: 0, warn: 0, error: 0 }, ...(full ? { nextBefore: page[0].seq } : {}) };
  };
  const first = serve();
  let shown = first.items;
  let cursor = pagingCursor(undefined, first.nextBefore);
  for (let guard = 0; cursor != null && guard < 10; guard++) {
    const p = serve(cursor);
    shown = [...p.items, ...shown];
    cursor = pagingCursor(olderCursorAfter(p), first.nextBefore);
  }
  const seqs = shown.map((e) => e.seq);
  assert.equal(new Set(seqs).size, seqs.length, "no row appears twice");
  for (let s = 1; s <= 10; s++) assert.ok(shown.some((e) => e.message === `line ${s}`), `line ${s} is reached`);
});

test("the older-page cursor is the server's nextBefore, not the first row's seq", () => {
  assert.equal(olderCursorAfter({ items: [], counts: { info: 0, warn: 0, error: 0 }, nextBefore: 7 }), 7);
  assert.equal(olderCursorAfter({ items: [], counts: { info: 0, warn: 0, error: 0 } }), null, "a short page without a cursor ends it");
  assert.equal(pagingCursor(undefined, 21), 21, "the first page's cursor");
  assert.equal(pagingCursor(4, 21), 4, "once an older page is loaded, its cursor");
  assert.equal(pagingCursor(null, 21), null, "an older page that ended ends the paging");
});

test("the Load older button: a short folded first page shows it; hasMore=false hides it; no lines hides it", () => {
  assert.equal(showLoadOlder(true, 3), true, "a short folded page keeps the button");
  assert.equal(showLoadOlder(false, 3), false, "once an older load came back empty, it is hidden");
  assert.equal(showLoadOlder(true, 0), false, "no lines to hang it on");
});

test("the page shows the Load older button through showLoadOlder (a revert to the folded-length guard is caught)", () => {
  const src = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  assert.match(src, /\{showLoadOlder\(pagingCursor\(olderCursor, log\.data\?\.nextBefore\) != null, items\.length\) && \(/);
  assert.doesNotMatch(src, /base\.length >= api\.LOG_PAGE_SIZE/);
});

test("Load older pages by the paging cursor, not the first row's seq (a fold's seq is its newest line)", () => {
  const src = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  assert.match(src, /const before = pagingCursor\(olderCursor, log\.data\?\.nextBefore\);/);
  assert.match(src, /api\.getLog\(\{ \.\.\.paramsFor\(\), before, limit: api\.LOG_PAGE_SIZE \}\)/);
  assert.doesNotMatch(src, /before: oldest/);
  assert.doesNotMatch(src, /items\[0\]\?\.seq;\s*if \(oldest/);
});

test("Follow scrolls to the bottom for a new line at the end, or when following is turned on; not for prepends, pauses or off", () => {
  assert.equal(followsBottom(10, 11, true, false, true), true, "a new newest line while following");
  assert.equal(followsBottom(10, 10, true, false, true), false, "older lines prepended: the newest is unchanged");
  assert.equal(followsBottom(10, 11, true, true, true), false, "paused: the person scrolled up");
  assert.equal(followsBottom(10, 11, false, false, false), false, "not following");
  assert.equal(followsBottom(10, 10, true, false, false), true, "Follow turned on with the same newest line: go to the newest");
});

test("Load older keeps the distance from the bottom", () => {
  // The view was 300 px above the bottom; 40 rows (800 px) are added above it.
  assert.equal(keptScrollTop(2000 + 800, 300), 2500);
});

test("the page scrolls through followsBottom and keeps the distance from the bottom through keptScrollTop", () => {
  const src = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  assert.match(src, /followsBottom\(seen\.current\.newest, newestSeq, follow, paused, seen\.current\.on\)/);
  assert.match(src, /keptScrollTop\(el\.scrollHeight, keepFromBottom\.current\)/);
  assert.doesNotMatch(src, /\[items\.length, follow, paused\]/);
});

test("the badges show the live read while there is one, else the last load's, else zeros", () => {
  const live = { info: 5, warn: 2, error: 0 };
  const load = { info: 3, warn: 1, error: 0 };
  assert.deepEqual(shownCounts(live, load), live);
  assert.deepEqual(shownCounts(null, load), load);
  assert.deepEqual(shownCounts(null, null), { info: 0, warn: 0, error: 0 });
});

test("a count read in flight when Follow stops is dropped, not written over the new filter", async () => {
  let tick: (() => void) | null = null;
  const pending: ((c: { info: number; warn: number; error: number }) => void)[] = [];
  const written: unknown[] = [];
  const stop = startCountReads(
    () => new Promise((res) => pending.push(res)),
    (c) => written.push(c),
    4_000,
    (fn) => { tick = fn; return 1; },
    () => {},
  );
  tick!();
  stop();
  pending[0]({ info: 9, warn: 9, error: 9 });
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(written, []);
});

test("a count read that lands while Follow is on is written", async () => {
  let tick: (() => void) | null = null;
  const pending: ((c: { info: number; warn: number; error: number }) => void)[] = [];
  const written: unknown[] = [];
  const stop = startCountReads(
    () => new Promise((res) => pending.push(res)),
    (c) => written.push(c),
    4_000,
    (fn) => { tick = fn; return 1; },
    () => {},
  );
  tick!();
  pending[0]({ info: 4, warn: 1, error: 0 });
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(written, [{ info: 4, warn: 1, error: 0 }]);
  stop();
});

// Load older keeps the distance from the bottom (review2-932): loadOlder captures it before the older lines are added,
// and the layout effect restores it. Removing the capture leaves the lines jumping, so this pin goes red then.
test("Load older captures the distance from the bottom before it adds lines, and the layout effect restores it", () => {
  const src = readFileSync(new URL("./SystemLog.tsx", import.meta.url), "utf8");
  const start = src.indexOf("const loadOlder = async");
  assert.ok(start > 0, "loadOlder is in SystemLog.tsx");
  const body = src.slice(start, start + 500);
  assert.match(body, /keepFromBottom\.current = el\.scrollHeight - el\.scrollTop;/);
  assert.ok(body.indexOf("keepFromBottom.current =") < body.indexOf("setOlder("), "the distance is taken before the lines are added");
  assert.match(src, /el\.scrollTop = keptScrollTop\(el\.scrollHeight, keepFromBottom\.current\);/);
});

// The live stream's lines are kept only when they fit the filters on screen, the time range included (F2).
const at = (iso: string, seq = 1): LogEvent => ({ seq, ts: iso, level: "info", kind: "note", source: "Web", message: "m", jobId: null, libraryId: null, workerId: null });
test("a live line outside a custom past range is not shown: the time range is compared with the line's time", () => {
  const range = { from: "2026-11-28T06:00:00.000Z", to: "2026-11-28T07:00:00.000Z" };
  assert.equal(matches(at("2026-11-28T06:30:00.000Z"), range), true);
  assert.equal(matches(at("2026-11-28T08:30:00.000Z"), range), false, "after the range's end");
  assert.equal(matches(at("2026-11-28T05:30:00.000Z"), range), false, "before the range's start");
  assert.equal(matches(at("2026-11-28T08:30:00.000Z"), {}), true, "no range: every time fits");
});

// The same minute reads once (F4): 'at 19:46'; a span across minutes reads as a range.
test("a folded line whose first and last fall in one minute reads once: 'at 19:46'; across minutes it is a range", () => {
  const first = new Date(2026, 10, 28, 19, 46, 5).toISOString();
  const sameLast = new Date(2026, 10, 28, 19, 46, 50).toISOString();
  const laterLast = new Date(2026, 10, 28, 19, 50, 0).toISOString();
  assert.equal(repeatWhen(first, sameLast), "at 19:46");
  assert.equal(repeatWhen(first, laterLast), "19:46 to 19:50");
});

// The server writes every step_start at plan time, before any step runs: a line that belongs to a step carries its
// stepIndex (1-based), and it goes to that step however far the sequence has moved.
const indexed = (e: LogEvent, stepIndex: number): LogEvent => ({ ...e, stepIndex });

test("a line with a step index goes to that step, not to the last step_start (plan-time step starts)", () => {
  const events = [
    ev("run_start", "Starting sample.mp4"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("note", "video one"), 1),
    indexed(ev("command", "encoder -i in"), 1),
    indexed(ev("note", "audio one"), 2),
    indexed(ev("decision", "Keep audio"), 2),
    indexed(ev("note", "saved one"), 3),
    ev("step_end", ""),
    ev("step_end", ""),
    ev("step_end", ""),
    ev("run_end", "Done"),
  ];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.lines.map((l) => l.text)), [["Starting sample.mp4", "video one"], ["audio one"], ["saved one", "Done"]]);
  assert.equal(out[0].command, "encoder -i in");
  assert.equal(out[1].decision, "Keep audio");
});

test("a line with no step index keeps the sequential rule (the block it arrives in)", () => {
  const events = [ev("step_start", ""), ev("note", "one"), ev("step_end", ""), ev("step_start", ""), ev("note", "two")];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.lines.map((l) => l.text)), [["one"], ["two"]]);
});

test("a numbered line for a step that is not listed stays out of the blocks; it does not fall into the block it arrives in", () => {
  const events = [ev("step_start", ""), indexed(ev("note", "odd index"), 9), ev("step_end", ""), ev("step_start", ""), ev("note", "second block")];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.lines.map((l) => l.text)), [[], ["second block"]]);
});

test("job-level lines stay in the sequence; an indexed line reaches its step on plan-time starts", () => {
  const events = [
    ev("queued", "queued"),
    ev("picked", "picked"),
    ev("run_start", "Starting sample.mp4"),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("note", "video one"), 1),
    indexed(ev("note", "saved one"), 3),
    ev("step_end", ""),
    ev("run_end", "Done"),
  ];
  const out = logsFromEvents(steps, events);
  assert.deepEqual(out.map((s) => s.lines.map((l) => l.text)), [["queued", "picked", "Starting sample.mp4", "video one"], [], ["saved one", "Done"]]);
});

// The job panel as text (Copy all and the .txt download). A fixture job from the mock, with the parts under test set.
async function detailWith(over: Partial<JobDetail>): Promise<JobDetail> {
  const job = JOBS.find((j) => j.state === "failed") ?? JOBS[0];
  return { ...(await getJob(job.id)), ...over };
}
const oneBlock = (over: Partial<JobDetail["logs"] extends (infer L)[] | null ? L : never> = {}) => [
  {
    index: 1,
    name: "Video",
    outcome: "done" as const,
    durationMs: 252000,
    decision: "Converting to HEVC",
    command: "ffmpeg -i x",
    values: [],
    lines: [{ time: "2026-12-02T21:03:11.004Z", level: "info" as const, text: "Encoding" }],
    ...over,
  },
];

test("the .txt: header labels padded to 12, the step blocks, the failure before History, the steps table last", async () => {
  const d = await detailWith({
    failure: { step: "Step 3 · Save", reason: "The disk was full", nextAction: "Free some space and retry", actionLabel: "Retry" },
    logs: oneBlock(),
  });
  const text = logText(d);
  assert.match(text, new RegExp(`^File: {7}${d.job.file.replace(/[.]/g, "\\.")}$`, "m"), "File is labelled and padded to 12 columns");
  const at = (s: string) => text.indexOf(s);
  assert.ok(at("== Step 1: Video") > 0 && at("Failed at:  Step 3 · Save") > at("== Step 1: Video"), "step blocks, then the failure paragraph");
  assert.ok(at("Next:       Free some space and retry") < at("== History =="), "the failure paragraph is before History");
  assert.ok(at("== History ==") < at("== Steps =="), "the steps table is last");
  assert.ok(text.endsWith("\n"));
});

test("a step's header has its took and outcome in words; its body has UTC times, the decision and command, then the lines", async () => {
  const text = logText(await detailWith({ logs: oneBlock() }));
  assert.ok(text.includes("== Step 1: Video · 4 min 12 s · Done =="), "header: took in words, outcome word");
  assert.ok(text.includes("21:03:11.004 INFO Converting to HEVC\n21:03:11.004 INFO $ ffmpeg -i x\n21:03:11.004 INFO Encoding"), "decision, command with $, then the lines");
});

test("a job without its detailed log says so and has no step blocks", async () => {
  const text = logText(await detailWith({ logs: null }));
  assert.ok(text.includes("The detailed log is no longer kept."));
  assert.equal(text.includes("== Step "), false);
});

test("took is in words: 0 s, seconds under a minute, minutes and seconds, and a dash when unknown", () => {
  assert.equal(tookText(0), "0 s");
  assert.equal(tookText(42000), "42 s");
  assert.equal(tookText(252000), "4 min 12 s");
  assert.equal(tookText(null), "—");
});

test("the size line: the one size rule (one decimal), and the percent smaller", async () => {
  const text = logText(await detailWith({ sizeBeforeBytes: 1.42e9, sizeAfterBytes: 310e6 }));
  assert.ok(text.includes("Size:       1.4 GB → 310.0 MB (78% smaller)"), text.split("\n").find((l) => l.startsWith("Size:")));
});

test("the .txt's name is ASCII: <file>-<local date started>-log.txt (a '·' name downloads as 'download')", async () => {
  const d = await detailWith({ startedAt: "2026-12-02T23:30:00.000Z" });
  const local = new Date("2026-12-02T23:30:00.000Z");
  const date = `${local.getFullYear()}-${String(local.getMonth() + 1).padStart(2, "0")}-${String(local.getDate()).padStart(2, "0")}`;
  assert.equal(logFileName(d), `${d.job.file}-${date}-log.txt`);
  assert.match(logFileName(d), /^[\x20-\x7e]+$/, "the name is printable ASCII");
});

// The successful encode-only run in the real order: lines on step 1 only, then job-level lines that come after it.
test("a successful encode-only run keeps all three steps; job-level lines go under Save; Video's decision stays", () => {
  const events = [
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("decision", "Encode with Quick Sync"), 1),
    indexed(ev("command", "ffmpeg -i in out"), 1),
    indexed(ev("note", "encoded"), 1),
    ev("decision", "complete: pass"),
    ev("note", "saved to library"),
    ev("run_end", "Done"),
  ];
  const okSteps: JobStep[] = [
    { ...steps[0], outcome: "done" },
    { ...steps[1], outcome: "nothing" },
    { ...steps[2], outcome: "done" },
  ];
  const out = logsFromEvents(okSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio", "Save"]);
  assert.equal(out[0].decision, "Encode with Quick Sync");
  assert.equal(out[0].command, "ffmpeg -i in out");
  assert.deepEqual(out[0].lines.map((l) => l.text), ["encoded"]);
  assert.equal(out[2].decision, "complete: pass");
  assert.deepEqual(out[2].lines.map((l) => l.text), ["saved to library", "Done"]);
});

// A job-level decision never overwrites the step's own decision: it becomes an info line.
test("a job-level decision on a step that already has its own becomes an info line", () => {
  const events = [
    ev("step_start", ""),
    indexed(ev("decision", "Own decision"), 1),
    ev("decision", "Safety check passed"),
    ev("step_end", ""),
  ];
  const out = logsFromEvents(steps.slice(0, 1), events);
  assert.equal(out[0].decision, "Own decision");
  assert.deepEqual(out[0].lines.map((l) => [l.level, l.text]), [["info", "Safety check passed"]]);
});

// A running job: the steps not started yet are 'waiting' and do not come back.
test("a running job shows its started steps, not the waiting ones", () => {
  const events = [
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_end", ""),
    indexed(ev("note", "video done"), 1),
    indexed(ev("note", "audio going"), 2),
  ];
  const runningSteps: JobStep[] = [
    { ...steps[0], outcome: "done" },
    { ...steps[1], outcome: "running" },
    { ...steps[2], outcome: "waiting" },
  ];
  const out = logsFromEvents(runningSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio"]);
  assert.deepEqual(out[1].lines.map((l) => l.text), ["audio going"]);
});

// The reviewer's probe: a job-level decision lands on Save before Save's own decision arrives. It is not lost: it moves
// into Save's lines, at its own time, and Save's own decision takes the slot.
test("a job-level decision placed before the step's own decision moves into the lines at its time; the own decision takes the slot", () => {
  const events = [
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    indexed(ev("note", "encoded"), 1),
    ev("decision", "complete: pass"),
    indexed(ev("note", "moved to library"), 3),
    indexed(ev("decision", "Save the result here"), 3),
    ev("run_end", "Done"),
  ];
  const okSteps: JobStep[] = [
    { ...steps[0], outcome: "done" },
    { ...steps[1], outcome: "nothing" },
    { ...steps[2], outcome: "done" },
  ];
  const out = logsFromEvents(okSteps, events);
  assert.equal(out[2].decision, "Save the result here");
  assert.deepEqual(out[2].lines.map((l) => [l.level, l.text]), [["info", "complete: pass"], ["info", "moved to library"], ["info", "Done"]]);
  assert.ok(out[2].lines[0].time < out[2].lines[1].time, "the moved line keeps its own time, first");
});

// A running job: the server marks every started step 'running'. The reached steps are up to the step running now (the first without a step_end).
const running: JobStep[] = [
  { ...steps[0], outcome: "running" },
  { ...steps[1], outcome: "running" },
  { ...steps[2], outcome: "running" },
];

test("a running job with indexed lines on step 1 only shows step 1", () => {
  const events = [ev("step_start", ""), ev("step_start", ""), ev("step_start", ""), indexed(ev("note", "video going"), 1)];
  const out = logsFromEvents(running, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.deepEqual(out[0].lines.map((l) => l.text), ["video going"]);
});

test("a running job with step 1 ended and indexed lines on steps 1 and 2 shows steps 1 and 2", () => {
  const events = [
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_start", ""),
    ev("step_end", ""),
    indexed(ev("note", "video done"), 1),
    indexed(ev("note", "audio going"), 2),
  ];
  assert.deepEqual(logsFromEvents(running, events).map((s) => s.name), ["Video", "Audio"]);
});

test("a running job with steps 1 and 2 ended shows all three steps, the third running", () => {
  const events = [ev("step_start", ""), ev("step_start", ""), ev("step_start", ""), ev("step_end", ""), ev("step_end", ""), ev("note", "plain")];
  assert.deepEqual(logsFromEvents(running, events).map((s) => s.name), ["Video", "Audio", "Save"]);
});

// The QA job (job6, live, Video running): every step_start and each plan-time decision is written at the job's start.
// The step running now is the first without a step_end, so Audio and Save do not show while Video runs.
const qaStart = (): LogEvent[] => [
  ev("run_start", "Starting Long.Kill.2026.mkv"),
  ev("probe", "H.264 1280×720, 300 s"),
  ev("step_start", ""),
  indexed(ev("decision", "Converting to HEVC (the file is H.264)"), 1),
  ev("step_start", ""),
  indexed(ev("decision", "Audio copied as is"), 2),
  ev("step_start", ""),
  indexed(ev("decision", "Saving next to the original as MKV"), 3),
];

test("QA job6, running at seq 10: only Video shows, with its decision; the plan-time Audio and Save stay out", () => {
  const out = logsFromEvents(running, qaStart());
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.equal(out[0].decision, "Converting to HEVC (the file is H.264)");
  assert.ok(!out.some((s) => s.decision === "Audio copied as is" || s.decision === "Saving next to the original as MKV"));
});

test("QA job6, running at seq 14: Video's warning, note, command and note are its lines; Audio and Save stay out", () => {
  const events = [
    ...qaStart(),
    indexed(ev("warning", "Converting on the processor: no Intel card.", "warn"), 1),
    indexed(ev("note", "Encoding on the processor (libx265)."), 1),
    indexed(ev("command", "ffmpeg -y -nostdin -progress pipe:1 -nostats -loglevel error"), 1),
    indexed(ev("note", "Encoded 0% (0:00:00), 3.2 KB, 0.1x"), 1),
  ];
  const out = logsFromEvents(running, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.equal(out[0].command, "ffmpeg -y -nostdin -progress pipe:1 -nostats -loglevel error");
  assert.deepEqual(out[0].lines.map((l) => [l.level, l.text]), [
    ["info", "Starting Long.Kill.2026.mkv"],
    ["info", "H.264 1280×720, 300 s"],
    ["warn", "Converting on the processor: no Intel card."],
    ["info", "Encoding on the processor (libx265)."],
    ["info", "Encoded 0% (0:00:00), 3.2 KB, 0.1x"],
  ]);
});

test("QA job6: Video's step_end arrives while Audio runs: Video and Audio show, Save stays out", () => {
  const out = logsFromEvents(running, [...qaStart(), ev("step_end", "")]);
  assert.deepEqual(out.map((s) => s.name), ["Video", "Audio"]);
  assert.equal(out[1].decision, "Audio copied as is");
});

test("QA job6, failed in Video: Video only, with its own decision and the failure; no Save line anywhere", () => {
  const events = [
    ...qaStart(),
    ev("step_end", ""),
    indexed(ev("error", "ffmpeg exited with code 255: encoded 189 frames", "error"), 1),
    ev("run_end", "Run failed"),
  ];
  const out = logsFromEvents(failedSteps, events);
  assert.deepEqual(out.map((s) => s.name), ["Video"]);
  assert.equal(out[0].decision, "Converting to HEVC (the file is H.264)");
  assert.ok(!JSON.stringify(out).includes("Saving next"));
});

// QA defects on the .txt (qa-1012-662f124.md), each pinned.
test("a step line or History line that is exactly a result code prints its word", async () => {
  const d = await detailWith({
    logs: oneBlock({ lines: [{ time: "2026-12-02T21:03:11.004Z", level: "info" as const, text: "failed" }] }),
    history: [{ time: "2026-12-02T21:05:00.000Z", level: "info" as const, text: "smaller" }],
  });
  const text = logText(d);
  assert.ok(text.includes("21:03:11.004 INFO Failed\n"), "the step line reads its word");
  assert.ok(text.includes("21:05:00 INFO Smaller\n"), "the History line reads its word");
  assert.equal(text.includes(" failed\n"), false, "the raw code is not printed");
});

test("the Result header: the state's word when the outcome is null; Running only while the job runs", async () => {
  const base = await detailWith({});
  const failed = logText({ ...base, job: { ...base.job, state: "failed", result: { ...base.job.result, outcome: null } } });
  assert.ok(failed.includes("Result:     Failed\n"), "a failed job without an outcome reads Failed");
  const skipped = logText({ ...base, job: { ...base.job, state: "skipped", result: { ...base.job.result, outcome: null } } });
  assert.ok(skipped.includes("Result:     Skipped\n"), "a skipped job reads Skipped");
  const running = logText({ ...base, job: { ...base.job, state: "running", result: { ...base.job.result, outcome: null } } });
  assert.ok(running.includes("Result:     Running\n"), "a running job reads Running");
});

test("the Result header says the original is left in place when this run replaced nothing (review-1146-4532780)", async () => {
  const base = await detailWith({});
  const withOutcome = (outcome: "smaller" | "bigger_replaced", originalLeftInPlace?: boolean) =>
    logText({ ...base, job: { ...base.job, state: "done", putBack: null, result: { ...base.job.result, outcome, warnings: 0, originalLeftInPlace } } });
  assert.ok(withOutcome("bigger_replaced", true).includes("Result:     Bigger, original left in place\n"));
  assert.ok(withOutcome("smaller", true).includes("Result:     Smaller, original left in place\n"));
  assert.ok(withOutcome("bigger_replaced").includes("Result:     Replaced, bigger (you chose to replace anyway)\n"));
  assert.ok(withOutcome("smaller").includes("Result:     Smaller\n"));
});

test("a size under 1 MB prints in KB", async () => {
  const text = logText(await detailWith({ sizeBeforeBytes: 512000, sizeAfterBytes: 300000 }));
  assert.ok(text.includes("Size:       512.0 KB → 300.0 KB (41% smaller)"), text.split("\n").find((l) => l.startsWith("Size:")));
});

test("Failed at: names the step by its number when a step's name matches the failure's step", async () => {
  const d = await detailWith({
    steps: [
      { index: 1, name: "Video", outcome: "done", durationMs: 0 },
      { index: 2, name: "Audio", outcome: "done", durationMs: 0 },
      { index: 3, name: "Save", outcome: "failed", durationMs: 0 },
    ],
    failure: { step: "Save", reason: "The disk was full", nextAction: "Free some space", actionLabel: "Retry" },
  });
  assert.ok(logText(d).includes("Failed at:  Step 3 · Save\n"));
  const unmatched = logText({ ...d, failure: { step: "Something else", reason: "r", nextAction: "n", actionLabel: "Retry" } });
  assert.ok(unmatched.includes("Failed at:  Something else\n"), "no matching step: the name alone");
});

// Take 5: no 'undefined' in the text for any server code, in any state; the size unit is chosen on the rounded value.
test("no result code, in any state, prints 'undefined' in the .txt", async () => {
  const base = await detailWith({});
  for (const state of ["failed", "done"] as const) {
    for (const code of ["smaller", "bigger_kept", "failed", "skipped", "skip", "may_pass", "fatal", "cancelled", "requeue"]) {
      const job = { ...base.job, state, result: { ...base.job.result, outcome: code as never } };
      const text = logText({ ...base, job });
      assert.equal(text.includes("undefined"), false, `${code} in state ${state}`);
    }
  }
});

test("a server code we do not name reads the job's state word", async () => {
  const base = await detailWith({});
  const job = { ...base.job, state: "failed" as const, result: { ...base.job.result, outcome: "fatal" as never } };
  assert.ok(logText({ ...base, job }).includes("Result:     Failed\n"));
});

test("the size unit is chosen on the rounded value: 999,999 B is 1 MB, 999,999,999 B is 1.00 GB", async () => {
  const small = logText(await detailWith({ sizeBeforeBytes: 999999, sizeAfterBytes: null }));
  assert.ok(small.includes("Size:       1.0 MB → —"), small.split("\n").find((l) => l.startsWith("Size:")));
  const big = logText(await detailWith({ sizeBeforeBytes: 999999999, sizeAfterBytes: null }));
  assert.ok(big.includes("Size:       1.0 GB → —"), big.split("\n").find((l) => l.startsWith("Size:")));
});

// Take 6: a non-ASCII file name folds to ASCII in the .txt's name (a non-ASCII name downloads as "download").
test("the .txt's name folds accents to ASCII and turns other characters into '_'", async () => {
  const base = await detailWith({ startedAt: "2026-12-02T23:30:00.000Z" });
  const local = new Date("2026-12-02T23:30:00.000Z");
  const date = `${local.getFullYear()}-${String(local.getMonth() + 1).padStart(2, "0")}-${String(local.getDate()).padStart(2, "0")}`;
  const named = (file: string) => ({ ...base, job: { ...base.job, file } });
  assert.equal(logFileName(named("Amélie.2001.mkv")), `Amelie.2001.mkv-${date}-log.txt`);
  const cjk = logFileName(named("日本.mkv"));
  assert.equal(cjk, `__.mkv-${date}-log.txt`);
  assert.match(cjk, /^[\x20-\x7e]+$/, "a CJK name gives only printable ASCII");
  assert.equal(logFileName(named("Wedding.Raw.2018.mov")), `Wedding.Raw.2018.mov-${date}-log.txt`, "an ASCII name is unchanged");
});
