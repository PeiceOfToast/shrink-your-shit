// A zone west of UTC, so a date read as UTC midnight shows the day before and the date tests below catch it.
// CI runs in UTC, where that bug would pass.
process.env.TZ = "America/Los_Angeles";
import { test } from "node:test";
import assert from "node:assert/strict";
import { filesTip, savedTip } from "./dayTip.ts";
import { dayName } from "./time.ts";
import type { DaySeries } from "../api/types.ts";

const day = (over: Partial<DaySeries> = {}): DaySeries => ({
  day: "2026-11-16",
  freedBytes: null,
  trashBytes: null,
  done: null,
  skipped: null,
  failed: null,
  ...over,
});

test("dayName reads a YYYY-MM-DD local day without shifting it by a zone", () => {
  // Parsed as UTC midnight, these would read as the day before in zones west of UTC.
  assert.equal(dayName("2026-11-01"), "1 Nov");
  assert.equal(dayName("2026-02-28"), "28 Feb");
  assert.equal(dayName("2026-11-16"), "16 Nov");
});

test("savedTip: a normal day shows freed and in-trash GB", () => {
  const t = savedTip(day({ freedBytes: 1.2e9, trashBytes: 0.4e9 }));
  assert.equal(t.title, "16 Nov");
  assert.deepEqual(t.rows, [
    { color: "ok", text: "Freed: 1.2 GB" },
    { color: "trash", text: "In the trash: 0.4 GB" },
  ]);
});

test("savedTip: a negative day reads as bigger that day, not freed", () => {
  const t = savedTip(day({ freedBytes: -2.5e9, trashBytes: 0 }));
  assert.deepEqual(t.rows, [
    { color: "ok", text: "2.5 GB bigger that day" },
    { color: "trash", text: "In the trash: 0.0 GB" },
  ]);
});

test("savedTip: a day with no data says so; a missing half says no data", () => {
  assert.deepEqual(savedTip(day()).rows, [{ text: "No data" }]);
  assert.deepEqual(savedTip(day({ freedBytes: 1e9 })).rows, [
    { color: "ok", text: "Freed: 1.0 GB" },
    { color: "trash", text: "In the trash: no data" },
  ]);
});

test("filesTip: done, skipped and failed counts", () => {
  const t = filesTip(day({ done: 1234, skipped: 3, failed: 0 }));
  assert.equal(t.title, "16 Nov");
  assert.deepEqual(t.rows, [
    { color: "ok", text: "Done: 1,234" },
    { color: "text2", text: "Skipped: 3" },
    { color: "bad", text: "Failed: 0" },
  ]);
});

test("filesTip: a null day says No data", () => {
  assert.deepEqual(filesTip(day()).rows, [{ text: "No data" }]);
});
