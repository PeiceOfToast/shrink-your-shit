// The library panel says why files would be skipped, in words, one line per reason code the server sends.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { previewSkipLine, previewSkipLines } from "./previewSkips.ts";

test("plan_failed says the count can't be converted, with the reason in brief", () => {
  assert.equal(
    previewSkipLine({ reason: "plan_failed", count: 3 }),
    "3 can't be converted with this workflow (for example, the result would have the same name as the original)",
  );
});

test("nothing_to_do says the count already matches, singular for one", () => {
  assert.equal(previewSkipLine({ reason: "nothing_to_do", count: 12 }), "12 already match this workflow");
  assert.equal(previewSkipLine({ reason: "nothing_to_do", count: 1 }), "1 already matches this workflow");
});

test("unknown says the count hasn't been checked yet, singular for one", () => {
  assert.equal(previewSkipLine({ reason: "unknown", count: 5 }), "5 haven't been checked yet");
  assert.equal(previewSkipLine({ reason: "unknown", count: 1 }), "1 hasn't been checked yet");
});

test("workflow_missing says there is no published version, with no count", () => {
  assert.equal(previewSkipLine({ reason: "workflow_missing", count: 1 }), "This workflow has no published version yet");
});

test("skipped is the fallback and shows its code", () => {
  assert.equal(previewSkipLine({ reason: "skipped", count: 2 }), "2 skipped (skipped)");
});

test("a code this build does not know shows generically and does not throw", () => {
  assert.equal(previewSkipLine({ reason: "disk_full", count: 2 }), "2 skipped (disk_full)");
});

test("counts of a thousand or more use separators", () => {
  assert.equal(previewSkipLine({ reason: "nothing_to_do", count: 1204 }), "1,204 already match this workflow");
});

test("lines keep the server's order and nothing is skipped gives no lines", () => {
  assert.deepEqual(
    previewSkipLines([
      { reason: "nothing_to_do", count: 12 },
      { reason: "plan_failed", count: 3 },
    ]),
    [
      "12 already match this workflow",
      "3 can't be converted with this workflow (for example, the result would have the same name as the original)",
    ],
  );
  assert.deepEqual(previewSkipLines([]), []);
  assert.deepEqual(previewSkipLines(undefined), []);
});

test("the panel shows one line per skip entry under the would-be-converted line", () => {
  const page = readFileSync(new URL("../pages/LibraryPanel.tsx", import.meta.url), "utf8");
  assert.match(page, /previewSkipLines\(prev\.data\.skipped\)\.map\(\(line\) => \(\s*<div className="hint" key=\{line\}>\{line\}<\/div>/);
});
