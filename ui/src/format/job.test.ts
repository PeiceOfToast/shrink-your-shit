import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { jobActionText, jobHint, jobResultText, jobResultTone, jobStepText, originalText, pctShown, progressCell, progressLine, progressPill, sizeBar, sizeText } from "./job.ts";
import { dayOf } from "./time.ts";
import type { Job, JobResult } from "../api/types.ts";

const GB = 1e9;

const result = (over: Partial<JobResult> = {}): JobResult => ({
  sizeBefore: 10 * GB,
  sizeAfter: null,
  outcome: null,
  failedStep: null,
  reason: null,
  warnings: 0,
  ...over,
});

const job = (over: Partial<Job> = {}): Job => ({
  id: "j1",
  state: "done",
  file: "Show S01E01.mkv",
  library: "TV Shows",
  workflow: "shrink-videos",
  worker: "worker-1",
  step: null,
  progress: null,
  queuedAt: null,
  startedAt: null,
  finishedAt: null,
  tookMs: null,
  result: result(),
  ...over,
});

const converting = { index: 3, count: 5, name: "Converting video" };

// The one size rule (the server's): base 1000, one decimal, half up; the unit chosen on the rounded value.
test("sizeText: the one size rule at each threshold", () => {
  assert.equal(sizeText(0), "0 B");
  assert.equal(sizeText(999), "999 B");
  assert.equal(sizeText(1000), "1.0 KB");
  assert.equal(sizeText(1050), "1.1 KB", "1.05 KB rounds half up to 1.1");
  assert.equal(sizeText(999_949), "999.9 KB");
  assert.equal(sizeText(999_950), "1.0 MB", "999.95 KB rounds to 1000.0 KB, so it reads 1.0 MB");
  assert.equal(sizeText(1_000_000), "1.0 MB");
  assert.equal(sizeText(1_250_000), "1.3 MB", "1.25 MB rounds half up to 1.3");
  assert.equal(sizeText(999_949_999), "999.9 MB");
  assert.equal(sizeText(999_999_999), "1.0 GB", "999.999999 MB rounds to 1000.0 MB, so it reads 1.0 GB");
  assert.equal(sizeText(1 * GB), "1.0 GB");
  assert.equal(sizeText(5.9 * GB), "5.9 GB");
  assert.equal(sizeText(18.4 * GB), "18.4 GB", "one decimal above 10 GB too");
});

test("a 20 MB clip freeing 15 MB reads '15.0 MB freed'", () => {
  const clip = job({ result: result({ sizeBefore: 20_000_000, sizeAfter: 5_000_000, outcome: "smaller" }) });
  assert.equal(jobResultText(clip), "75% smaller · 15.0 MB freed");
});

test("a smaller job saved next to its original says the original is left in place, not freed", () => {
  const beside = job({ result: result({ sizeAfter: 5.9 * GB, outcome: "smaller", originalLeftInPlace: true, warnings: 1 }) });
  assert.equal(jobResultText(beside), "41% smaller · original left in place · 1 warning");
  const replaced = job({ result: result({ sizeAfter: 5.9 * GB, outcome: "smaller", originalLeftInPlace: false }) });
  assert.equal(jobResultText(replaced), "41% smaller · 4.1 GB freed");
});

test("a replace-anyway result whose run replaced nothing says the original is left in place, as the server does", () => {
  const left = job({ result: result({ sizeAfter: 12 * GB, outcome: "bigger_replaced", originalLeftInPlace: true }) });
  assert.equal(jobResultText(left), "20% bigger · original left in place");
  const noSize = job({ result: result({ sizeAfter: null, outcome: "bigger_replaced", originalLeftInPlace: true, warnings: 2 }) });
  assert.equal(jobResultText(noSize), "Bigger · original left in place · 2 warnings");
  const replaced = job({ result: result({ sizeAfter: 12 * GB, outcome: "bigger_replaced" }) });
  assert.match(jobResultText(replaced), /^Replaced; the new file is 2\.0 GB bigger/);
  // Rounds as the server does, multiplying before dividing: 4 GB to 6.3 GB is 58% (dividing first would give 57%).
  const rounding = job({ result: result({ sizeBefore: 4 * GB, sizeAfter: 6.3 * GB, outcome: "bigger_replaced", originalLeftInPlace: true }) });
  assert.equal(jobResultText(rounding), "58% bigger · original left in place");
  assert.equal(sizeBar(10 * GB, 12 * GB, false, true, true).label, "Original left in place: the new file is 2.0 GB bigger");
  assert.equal(sizeBar(10 * GB, 12 * GB, false, true).label, "Replaced: the new file is 2.0 GB bigger");
});

test("jobStepText: the step, or the waiting and empty cases", () => {
  assert.equal(jobStepText(job({ state: "running", step: converting })), "Converting video · step 3 of 5");
  assert.equal(jobStepText(job({ state: "waiting" })), "Waiting for a worker");
  assert.equal(jobStepText(job({ state: "done" })), "—");
});

test("jobResultText: smaller, bigger, and warnings", () => {
  const smaller = job({ result: result({ sizeAfter: 5.9 * GB, outcome: "smaller" }) });
  assert.equal(jobResultText(smaller), "41% smaller · 4.1 GB freed");

  const bigger = job({ result: result({ sizeAfter: 10.8 * GB, outcome: "bigger_kept" }) });
  assert.equal(jobResultText(bigger), "8% bigger · original kept");

  const warned = job({ result: result({ sizeAfter: 5.9 * GB, outcome: "smaller", warnings: 1 }) });
  assert.equal(jobResultText(warned), "41% smaller · 4.1 GB freed · 1 warning");
  const warnedTwice = job({ result: result({ sizeAfter: 5.9 * GB, outcome: "smaller", warnings: 2 }) });
  assert.equal(jobResultText(warnedTwice), "41% smaller · 4.1 GB freed · 2 warnings");
});

test("jobResultText: failure shows its reason, or Failed without one", () => {
  assert.equal(jobResultText(job({ state: "failed", result: result({ outcome: "failed", reason: "Disk full" }) })), "Disk full");
  assert.equal(jobResultText(job({ state: "failed", result: result({ outcome: "failed" }) })), "Failed");
});

test("jobResultText: a running job estimates the saving, or shows a dash", () => {
  const estimating = job({ state: "running", result: result({ sizeBefore: 22 * GB, sizeAfter: 4.5 * GB }) });
  assert.equal(jobResultText(estimating), "about 17.5 GB saving");
  assert.equal(jobResultText(job({ state: "running", result: result() })), "—");
});

test("jobResultTone: ok when smaller, bad when failed, plain otherwise", () => {
  assert.equal(jobResultTone(job({ result: result({ outcome: "smaller" }) })), "ok");
  assert.equal(jobResultTone(job({ state: "failed", result: result({ outcome: "failed" }) })), "bad");
  assert.equal(jobResultTone(job({ result: result({ outcome: "bigger_kept" }) })), "");
});

test("jobHint: the step, then the estimate while running", () => {
  const running = job({ state: "running", step: converting, result: result({ sizeBefore: 22 * GB, sizeAfter: 4.5 * GB }) });
  assert.equal(jobHint(running), "Converting video · step 3 of 5 · about 17.5 GB saving");
  const done = job({ state: "done", step: converting, result: result({ sizeAfter: 5.9 * GB, outcome: "smaller" }) });
  assert.equal(jobHint(done), "Converting video · step 3 of 5");
});

test("originalText builds the Summary's Original line from action and until", () => {
  const until = new Date(2026, 11, 26, 14, 0).toISOString();
  assert.equal(originalText({ action: "trashed", until }), `In the trash until ${dayOf(until)}`);
  assert.equal(originalText({ action: "trashed", until: null }), "In the trash");
  assert.equal(originalText({ action: "deleted", until: null }), "Deleted");
  assert.equal(originalText({ action: "restored", until: null }), "Put back: the original is in place, the converted file was removed");
  assert.equal(originalText({ action: "not_yet", until: null }), "Not touched yet");
  assert.equal(originalText({ action: "not_touched", until: null }), "Left where it was");
});

// A check kept the original (no size to compare): the reason shows, not a percentage.
test("jobResultText: a size-kept job keeps its percentage", () => {
  assert.equal(jobResultText(job({ result: result({ sizeAfter: 10.8 * GB, outcome: "bigger_kept" }) })), "8% bigger · original kept");
});

test("jobResultText: a check-kept job says Original kept, then its reason, not a percentage", () => {
  const reason = "The playback test of the new file played nothing from its sample, so the original is kept.";
  assert.equal(jobResultText(job({ result: result({ sizeAfter: null, outcome: "bigger_kept", reason }) })), `Original kept · ${reason}`);
});

test("jobResultText: a check-kept job keeps its warnings after the reason", () => {
  assert.equal(jobResultText(job({ result: result({ sizeAfter: null, outcome: "bigger_kept", reason: "similarity 0.852 below 0.93", warnings: 2 }) })), "Original kept · similarity 0.852 below 0.93 · 2 warnings");
});

test("jobResultText: a kept result of the same size says so, as the server's done line does", () => {
  assert.equal(jobResultText(job({ result: result({ sizeAfter: 10 * GB, outcome: "bigger_kept" }) })), "Same size · original kept");
});

test("jobResultText: a kept growth that rounds to 0% says less than 1%, not 0%", () => {
  const r = result({ sizeBefore: 10_000_000_000, sizeAfter: 10_000_000_001, outcome: "bigger_kept", warnings: 1 });
  assert.equal(jobResultText(job({ result: r })), "Less than 1% bigger · original kept · 1 warning");
});

test("jobResultText: a kept growth rounds a half as the server does (4 GB -> 6.3 GB is 58%)", () => {
  assert.equal(jobResultText(job({ result: result({ sizeBefore: 4e9, sizeAfter: 6.3e9, outcome: "bigger_kept" }) })), "58% bigger · original kept");
});

test("jobResultText: a kept result from a 0-byte original says Original kept, not Infinity% (as the server)", () => {
  assert.equal(jobResultText(job({ result: result({ sizeBefore: 0, sizeAfter: 5, outcome: "bigger_kept" }) })), "Original kept");
});

test("jobResultText: a check-kept job with no reason says Original kept", () => {
  assert.equal(jobResultText(job({ result: result({ sizeAfter: null, outcome: "bigger_kept" }) })), "Original kept");
});

test("jobActionText: success text when nothing was refused, the server's sentence when it was", () => {
  assert.equal(jobActionText({ done: ["1"], refused: [] }, "Queued to try again."), "Queued to try again.");
  const message = "The original is in the trash. Put it back before running this file again.";
  assert.equal(jobActionText({ done: [], refused: [{ id: "1", code: "not_retryable", message }] }, "Queued to try again."), message);
});

// Skipped, failed and waiting jobs have no outcome but a reason: the list shows the reason, not a dash (job list brief).
test("jobResultText: a job with no outcome shows the server's reason, and a dash without one", () => {
  const waiting = "Waiting: only 4 GB free on the library's disk.";
  assert.equal(jobResultText(job({ state: "waiting", result: result({ sizeAfter: null, outcome: null, reason: waiting }) })), waiting);
  const retry = "try 1 of 3 failed; again after 5m0s";
  assert.equal(jobResultText(job({ state: "failed", result: result({ sizeAfter: null, outcome: null, reason: retry }) })), retry);
  assert.equal(jobResultText(job({ state: "done", result: result({ sizeAfter: null, outcome: null }) })), "—");
});

test("jobResultText: a skipped job shows its reason, or Skipped without one", () => {
  assert.equal(jobResultText(job({ state: "skipped", result: result({ sizeAfter: null, outcome: "skipped", reason: "Already in HEVC." }) })), "Already in HEVC.");
  assert.equal(jobResultText(job({ state: "skipped", result: result({ sizeAfter: null, outcome: "skipped" }) })), "Skipped");
});

test("jobResultText: a running job's estimate is unchanged, even with a reason", () => {
  assert.equal(jobResultText(job({ state: "running", result: result({ sizeBefore: 10 * GB, sizeAfter: 4 * GB, outcome: null, reason: "x" }) })), "about 6.0 GB saving");
});

test("jobResultTone: a job that failed by state is red, even with no outcome", () => {
  assert.equal(jobResultTone(job({ state: "failed", result: result({ sizeAfter: null, outcome: null }) })), "bad");
  assert.equal(jobResultTone(job({ state: "done", result: result({ sizeAfter: null, outcome: null }) })), "");
});

// A running job shows its estimate, or a dash until it has one, never a reason (review #981).
test("jobResultText: a running job with no estimate yet shows a dash, not its reason", () => {
  assert.equal(jobResultText(job({ state: "running", result: result({ sizeAfter: null, outcome: null, reason: "try 1 of 3 failed" }) })), "—");
});

// The Job page's Summary bar prints the job's sizes with sizeText, so a MB job reads "9.6 MB → 2.7 MB" (not "0.0 GB").
test("the Job page's Summary bar and media sizes use sizeText, not formatGB", () => {
  assert.equal(sizeText(9.6e6), "9.6 MB");
  assert.equal(sizeText(2.7e6), "2.7 MB");
  const page = readFileSync(new URL("../pages/JobDetail.tsx", import.meta.url), "utf8");
  assert.match(page, /`\$\{sizeText\(d\.sizeBeforeBytes\)\} → \$\{d\.sizeAfterBytes != null \? sizeText\(d\.sizeAfterBytes\) : "—"\}`/);
  assert.doesNotMatch(page, /formatGB/, "JobDetail no longer uses formatGB for job sizes");
});

// The Job page's loader passes the job's attempt, so the events request asks for the current attempt only (?attempt=N).
test("JobDetail passes the job's attempt to getJobEvents", () => {
  const page = readFileSync(new URL("../pages/JobDetail.tsx", import.meta.url), "utf8");
  assert.match(page, /api\.getJobEvents\(id, job\.attempt\)/);
});

// The converting card: a whole percent, or words while there is no real one. Never "0%" for a running job.
test("the converting pill: the step and a whole percent; words, never 0%, while there is no real percent", () => {
  const step = { index: 1, count: 3, name: "Video" };
  assert.equal(progressPill({ state: "running", step, progress: { pct: 42 } }), "Video · 42%");
  assert.equal(progressPill({ state: "running", step, progress: { pct: 0 } }), "Starting Video");
  assert.equal(progressPill({ state: "running", step, progress: { pct: 0.4 } }), "Starting Video");
  assert.equal(progressPill({ state: "running", step, progress: null }), "Starting Video");
  assert.equal(progressPill({ state: "running", step: null, progress: null }), "Checking the file");
  assert.equal(progressPill({ state: "waiting", step: null, progress: null }), "Waiting for a worker");
});

test("the detail line: fps, the speed multiple, time left, the encoder; each part left out while unknown", () => {
  const at1420 = new Date(2026, 10, 26, 14, 20).getTime();
  assert.equal(progressLine({ fps: 38, speed: 2.3, etaMs: 240_000 }, "Intel Quick Sync", at1420), "4 min left (done about 14:24) · Intel Quick Sync");
  assert.equal(progressLine({ fps: null, speed: 0.9, etaMs: 30_000 }, "CPU (x265)", at1420), "under a minute left · CPU (x265)");
  assert.equal(progressLine(null, "VA-API"), "VA-API");
  assert.equal(progressLine({ fps: null, speed: null, etaMs: null }, null), null);
});

test("the Progress cell: the whole percent, or a dash until there is a real one", () => {
  assert.equal(progressCell({ pct: 62 }), "62 %");
  assert.equal(progressCell({ pct: 0 }), "—");
  assert.equal(progressCell(null), "—");
});

test("the Dashboard card and the Jobs list read the live store, and the Dashboard prints no bare 0% for a running job", () => {
  const dash = readFileSync(new URL("../pages/Dashboard.tsx", import.meta.url), "utf8");
  assert.match(dash, /useLiveProgress\(j\.id\)/);
  assert.match(dash, /progressPill\(\{ state: j\.state, step, progress \}\)/);
  assert.doesNotMatch(dash, /progress\?\.pct \?\? 0/);
  const jobs = readFileSync(new URL("../pages/Jobs.tsx", import.meta.url), "utf8");
  assert.match(jobs, /progressCell\(live \?\? j\.progress\)/);
});

test("the percent on screen is clamped to 0 to 100: a stray 150 reads 100%, a negative reads 0", () => {
  const step = { index: 1, count: 3, name: "Video" };
  assert.equal(pctShown(150), 100);
  assert.equal(pctShown(-3), 0);
  assert.equal(pctShown(42.4), 42);
  assert.equal(progressPill({ state: "running", step, progress: { pct: 150 } }), "Video · 100%");
  assert.equal(progressCell({ pct: 150 }), "100 %");
});

test("a retried job with no new frame yet says where it is in words, not the earlier attempt's percent", () => {
  // The retry's overview copy has no progress; the store was cleared by its job.state frame (see live.test.ts).
  assert.equal(progressPill({ state: "running", step: null, progress: null }), "Checking the file");
  assert.equal(progressCell(null), "—");
});

test("the Step cell's text follows the step it is given: a live step change shows", () => {
  const overview = { state: "running", step: { index: 1, count: 3, name: "Video" } };
  const live = { index: 2, count: 3, name: "Audio" };
  assert.equal(jobStepText({ ...overview, step: live } as never), "Audio · step 2 of 3");
  assert.equal(jobStepText(overview as never), "Video · step 1 of 3");
});

test("the Jobs list and the Dashboard read live progress only while the job runs, and the Jobs Step cell is live", () => {
  const jobs = readFileSync(new URL("../pages/Jobs.tsx", import.meta.url), "utf8");
  assert.match(jobs, /liveWhileRunning\(j\.state, useLiveProgress\(j\.id\)\)/);
  assert.match(jobs, /jobStepText\(\{ \.\.\.j, step: live\?\.step \?\? j\.step \}\)/);
  const dash = readFileSync(new URL("../pages/Dashboard.tsx", import.meta.url), "utf8");
  assert.match(dash, /liveWhileRunning\(j\.state, useLiveProgress\(j\.id\)\)/);
});
