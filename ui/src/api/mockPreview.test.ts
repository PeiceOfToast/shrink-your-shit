// The mock library preview has a plan_failed and a nothing_to_do entry, so the panel shows why files are skipped.
import assert from "node:assert/strict";
import { test } from "node:test";
import { getLibraries, getPreview } from "./mockLibraries.ts";

test("the mock preview's skipped entries are plan_failed and nothing_to_do, most first, and add up", async () => {
  const lib = (await getLibraries())[0];
  const p = await getPreview(lib.id, "shrink-videos");
  const reasons = p.skipped.map((s) => s.reason);
  assert.deepEqual(reasons, ["nothing_to_do", "plan_failed"]);
  const skippedTotal = p.skipped.reduce((sum, s) => sum + s.count, 0);
  assert.equal(p.wouldConvert + skippedTotal, p.total);
  assert.ok(p.skipped.every((s) => s.count > 0));
});
