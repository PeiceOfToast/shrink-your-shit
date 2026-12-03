// The refresh rules: a frame refreshes the loads that show its views (untagged loads refresh on every frame); a resync
// refreshes all; a burst of frames in one window runs one refresh per view.
import assert from "node:assert/strict";
import { test } from "node:test";
import { onRefresh, refreshAll, refreshViews } from "./refresh.ts";
import { batchViews } from "./live.ts";

test("a frame refreshes only the loads that show one of its views, and untagged loads on every frame", () => {
  const ran: string[] = [];
  const off = [
    onRefresh(() => ran.push("jobs"), ["jobs"]),
    onRefresh(() => ran.push("workers"), ["workers", "worker"]),
    onRefresh(() => ran.push("untagged")),
  ];
  refreshViews(["worker"]);
  assert.deepEqual(ran, ["workers", "untagged"]);
  ran.length = 0;
  refreshViews(["jobs", "overview"]);
  assert.deepEqual(ran, ["jobs", "untagged"]);
  off.forEach((f) => f());
});

test("a resync refreshes every load; an unsubscribed load stops", () => {
  const ran: string[] = [];
  const offA = onRefresh(() => ran.push("a"), ["jobs"]);
  const offB = onRefresh(() => ran.push("b"));
  refreshAll();
  assert.deepEqual(ran, ["a", "b"]);
  offA();
  ran.length = 0;
  refreshAll();
  assert.deepEqual(ran, ["b"]);
  offB();
});

test("a burst inside one window runs once with the union of its views", () => {
  const runs: string[][] = [];
  let queued: (() => void) | null = null;
  const batch = batchViews((v) => runs.push(v), 1000, (fn) => {
    queued = fn;
  });
  batch(["jobs"]);
  batch(["jobs", "overview"]);
  assert.deepEqual(runs, []);
  queued!();
  assert.deepEqual(runs, [["jobs", "overview"]]);
  batch(["workers"]);
  queued!();
  assert.deepEqual(runs, [["jobs", "overview"], ["workers"]]);
});
