// The Jobs list's Columns: what is remembered, and that the header and each row hide the same columns.
// The page can't render in a node test, so the Jobs page checks are source pins, like jobDetailProgress.test.ts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { parseHiddenColumns } from "./jobColumns.ts";

test("a missing, broken or wrong-shaped stored value hides nothing", () => {
  assert.deepEqual(parseHiddenColumns(null), []);
  assert.deepEqual(parseHiddenColumns(""), []);
  assert.deepEqual(parseHiddenColumns("{not json"), []);
  assert.deepEqual(parseHiddenColumns('{"step":true}'), []);
  assert.deepEqual(parseHiddenColumns('"step"'), []);
});

test("only known optional columns come back, in the list's order, and File can never be hidden", () => {
  assert.deepEqual(parseHiddenColumns('["result","step"]'), ["step", "result"]);
  assert.deepEqual(parseHiddenColumns('["file","nope","when"]'), ["when"]);
  assert.deepEqual(parseHiddenColumns('["status","status"]'), ["status"]);
});

test("the header and each row hide a column together: every optional column is checked in both", () => {
  const jobs = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  for (const key of ["status", "step", "progress", "when", "result"]) {
    const hits = jobs.split(`!hidden.includes("${key}")`).length - 1;
    assert.ok(hits >= 2, `${key} is checked in the header and in the row (found ${hits})`);
  }
  assert.match(jobs, /<JobsHead hidden=\{hidden\} \/>/);
  assert.match(jobs, /<JobRow key=\{j\.id\} j=\{j\} filter=\{filter\} hidden=\{hidden\} \/>/);
});

test("the Columns button opens a checkbox menu, Escape closes it with focus back on the button, a press outside closes it", () => {
  const jobs = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  assert.match(jobs, /aria-expanded=\{cols\.open\}/);
  assert.match(jobs, /role="group" aria-label="Columns shown"/);
  assert.match(jobs, /type="checkbox" checked=\{!hidden\.includes\(c\.key\)\}/);
  assert.match(jobs, /e.key === "Escape" && cols.open/);
  assert.match(jobs, /cols\.btn\.current\?\.focus\(\)/);
  assert.match(jobs, /document\.addEventListener\("pointerdown", onDown\)/);
});

test("a choice is saved as it is made, and WorkerPage's recent jobs keep every column", () => {
  const jobs = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  assert.match(jobs, /saveHiddenColumns\(next\)/);
  assert.match(jobs, /hidden = \[\]\s*\}: \{ j: Job; filter: string; hidden\?: Hidden \}/);
  const css = readFileSync(new URL("../styles/panels.css", import.meta.url), "utf8");
  assert.match(css, /\.jd-menu label \{/);
});
