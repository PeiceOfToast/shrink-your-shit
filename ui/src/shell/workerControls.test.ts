// The worker controls on the real build (manager row 4608309a): the top-bar switch is not hidden on the sample gate
// (only a missing summary hides it), and the graphics-card lines are gated on the workers group, not on every group.
// The pages can't render in a node test, so these pin their source.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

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
