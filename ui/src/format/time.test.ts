import { test } from "node:test";
import assert from "node:assert/strict";
import { ago, clock, clockPrecise, dayClock, dayOf, doneAbout, duration, freeAbout, jobWhen, timeLeft } from "./time.ts";

// Local-time dates, so the tests hold in any zone.
const local = (y: number, mo: number, d: number, h: number, mi: number, s = 0, ms = 0) =>
  new Date(y, mo, d, h, mi, s, ms).toISOString();
const NOW = Date.parse(local(2026, 10, 26, 14, 20));

test("clock is local HH:MM", () => {
  assert.equal(clock(local(2026, 10, 26, 14, 2)), "14:02");
});

test("clockPrecise keeps milliseconds", () => {
  assert.equal(clockPrecise(local(2026, 10, 26, 14, 2, 10, 204)), "14:02:10.204");
});

test("dayClock says today, yesterday, tomorrow, or the date", () => {
  assert.equal(dayClock(local(2026, 10, 26, 13, 10), NOW), "today 13:10");
  assert.equal(dayClock(local(2026, 10, 25, 22, 10), NOW), "yesterday 22:10");
  assert.equal(dayClock(local(2026, 10, 27, 2, 0), NOW), "tomorrow 02:00");
  assert.equal(dayClock(local(2026, 10, 20, 9, 5), NOW), "20 Nov 09:05");
});

test("ago reads just now, minutes, then the day", () => {
  assert.equal(ago(new Date(NOW - 10_000).toISOString(), NOW), "just now");
  assert.equal(ago(new Date(NOW - 4 * 60_000).toISOString(), NOW), "4 min ago");
  assert.equal(ago(local(2026, 10, 25, 22, 10), NOW), "yesterday 22:10");
});

test("duration is m:ss, or h:mm:ss from an hour", () => {
  assert.equal(duration(42_000), "0:42");
  assert.equal(duration(708_000), "11:48");
  assert.equal(duration(7_092_000), "1:58:12");
});

test("timeLeft rounds up to minutes", () => {
  assert.equal(timeLeft(180_000), "3 min left");
  assert.equal(timeLeft(170_000), "3 min left");
  assert.equal(timeLeft(20_000), "under a minute left");
  assert.equal(timeLeft(null), null);
});

const MIN = 60_000;

test("doneAbout gives the clock a running job should finish at", () => {
  assert.equal(doneAbout(21 * MIN, NOW), "done about 14:41");
  assert.equal(doneAbout(null, NOW), null);
  assert.equal(doneAbout(59_999, NOW), null); // under a minute: the line says so, no clock
});

test("doneAbout names the day past midnight", () => {
  const lateNow = Date.parse(local(2026, 10, 26, 23, 50));
  assert.equal(doneAbout(30 * MIN, lateNow), "done about tomorrow 00:20");
});

test("freeAbout gives when a busy worker frees a slot", () => {
  assert.equal(freeAbout(local(2026, 10, 26, 14, 41), NOW), "free in about 21 min");
  assert.equal(freeAbout(local(2026, 10, 26, 14, 20, 30), NOW), "free in under a minute");
  assert.equal(freeAbout(local(2026, 10, 26, 16, 5), NOW), "free at 16:05");
  assert.equal(freeAbout(null, NOW), null);
  assert.equal(freeAbout(local(2026, 10, 27, 0, 20), NOW), "free tomorrow 00:20");
  assert.equal(freeAbout(local(2026, 10, 26, 15, 19, 1), NOW), "free at 15:19"); // 59 min 1 s: a clock, not "about 60 min"
  assert.equal(freeAbout(local(2026, 10, 26, 15, 19), NOW), "free in about 59 min");
});

test("freeAbout says nothing once that time has passed", () => {
  assert.equal(freeAbout(local(2026, 10, 26, 14, 10), NOW), null);
  assert.equal(freeAbout(local(2026, 10, 26, 14, 20), NOW), null);
  assert.equal(freeAbout(local(2026, 10, 25, 14, 10), NOW), null);
});

test("jobWhen adds the expected finish to a running job", () => {
  const base = { id: "x", file: "f", library: "L", workflow: "w", worker: "", step: null, progress: null, queuedAt: null, finishedAt: null, tookMs: null, result: { sizeBefore: 1, sizeAfter: null, outcome: null, failedStep: null, reason: null, warnings: 0 } };
  const running = { ...base, state: "running" as const, startedAt: local(2026, 10, 26, 14, 2) };
  assert.equal(jobWhen(running, 39 * MIN, NOW), "from 14:02 · done about 14:59");
  assert.equal(jobWhen(running, 30_000, NOW), "from 14:02");
  assert.equal(jobWhen(running, null, NOW), "from 14:02");
});

test("jobWhen follows the job state", () => {
  const base = { id: "x", file: "f", library: "L", workflow: "w", worker: "", step: null, progress: null, result: { sizeBefore: 1, sizeAfter: null, outcome: null, failedStep: null, reason: null, warnings: 0 } };
  assert.equal(jobWhen({ ...base, state: "running", startedAt: local(2026, 10, 26, 14, 2), queuedAt: null, finishedAt: null, tookMs: null }), "from 14:02");
  assert.equal(jobWhen({ ...base, state: "waiting", startedAt: null, queuedAt: local(2026, 10, 26, 13, 20), finishedAt: null, tookMs: null }), "queued 13:20");
  assert.equal(jobWhen({ ...base, state: "done", startedAt: null, queuedAt: null, finishedAt: null, tookMs: 380_000 }), "took 6:20");
});

test("dayOf names the day without a clock", () => {
  assert.equal(dayOf(local(2026, 10, 16, 9, 30)), "16 Nov");
});
