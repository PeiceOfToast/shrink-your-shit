import { test } from "node:test";
import assert from "node:assert/strict";
import { sizeBar } from "./job.ts";

test("a put-back job's bar is full and neutral, and its label says the sizes are undone (no green saving bar)", () => {
  const bar = sizeBar(1.3e9, 340e6, true);
  assert.equal(bar.ratio, 1);
  assert.equal(bar.undone, true);
  assert.equal(bar.label, "Put back: was 1.3 GB, 340.0 MB undone");
});

test("a job that was not put back fills to its new size, in the saving colour", () => {
  const bar = sizeBar(1.3e9, 340e6, false);
  assert.ok(Math.abs(bar.ratio - 340 / 1300) < 1e-9, String(bar.ratio));
  assert.equal(bar.undone, false);
  assert.equal(bar.label, "Size 1.3 GB before, 340.0 MB after");
});

test("a job with no new size yet has an empty bar and says so", () => {
  const bar = sizeBar(1.3e9, null, false);
  assert.equal(bar.ratio, 0);
  assert.equal(bar.label, "Size 1.3 GB before, not yet after");
});
