// The worker controls on the real build (manager row 4608309a): the top-bar switch is not hidden on the sample gate
// (only a missing summary hides it), and the graphics-card lines are gated on the workers group, not on every group.
// The pages can't render in a node test, so these pin their source.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getWorkers, pauseWorker, resumeWorker } from "../api/mockWorkers.ts";

test("the top-bar switch is shown on the real build: only a missing summary hides it", () => {
  const src = readFileSync(new URL("./WorkersSwitch.tsx", import.meta.url), "utf8");
  assert.match(src, /if \(!summary\) return null;/);
  assert.doesNotMatch(src, /sampleOnly\(\)/);
});

test("the graphics-card lines are hidden only while the workers group is sample data", () => {
  const src = readFileSync(new URL("../pages/flowParts.tsx", import.meta.url), "utf8");
  assert.match(src, /sampleOnly\("workers"\)\) return \[\];/);
  assert.doesNotMatch(src, /sampleOnly\(\)\) return \[\];/);
});

// F1 (#961): a worker's own pause is stored with paused true; the queue state stays idle or converting. The page and the
// pill read paused, so the pause shows and Resume is offered.
test("the mock: a worker's own pause sets paused and keeps the queue state; resume clears it (as the server does)", async () => {
  const id = (await getWorkers()).find((w) => w.state !== "offline")!.id;
  const held = await pauseWorker(id, true);
  assert.equal(held.paused, true);
  assert.notEqual(held.state, "paused");
  const back = await resumeWorker(id);
  assert.equal(back.paused, false);
});

test("the worker page offers Pause and Resume on paused, not on the queue state", () => {
  const page = readFileSync(new URL("../pages/WorkerPage.tsx", import.meta.url), "utf8");
  assert.match(page, /\{!offline && !w\.paused && \(/);
  assert.match(page, /\{w\.paused && \(/);
  assert.doesNotMatch(page, /w\.state (===|!==) "paused"/);
});

test("the pill says Paused for the worker's own pause as well as the all-workers switch", () => {
  const parts = readFileSync(new URL("../pages/workerParts.tsx", import.meta.url), "utf8");
  assert.match(parts, /const paused = \(w\.paused \|\| w\.pausedGlobally\) && w\.state !== "offline";/);
});

