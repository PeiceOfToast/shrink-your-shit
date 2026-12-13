import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// "free in about N min" counts down, and the Workers list only redraws on an event, so a long encode froze the number
// (review-1127-01b3469). Each row with a free time redraws on a 30 s timer, and stops it when the time goes away.
test("a worker row with a free time redraws every 30 s", () => {
  const src = readFileSync(new URL("./Workers.tsx", import.meta.url), "utf8");
  const row = src.slice(src.indexOf("function WorkerRow"), src.indexOf("export function Workers"));
  assert.match(row, /if \(!w\.busyUntil\) return;\s*const t = setInterval\(\(\) => setTick\(\(n\) => n \+ 1\), 30_000\);\s*return \(\) => clearInterval\(t\);\s*\}, \[w\.busyUntil\]\);/);
  assert.ok(row.indexOf("setInterval") < row.indexOf("freeAbout(w.busyUntil)"));
});
