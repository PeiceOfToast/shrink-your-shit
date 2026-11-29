// Page 10's libraries (#997 real build): a refusal of the libraries save shows under its row, and leaving the page stops
// every folder-test wait. The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("./WorkerPage.tsx", import.meta.url), "utf8");

test("a libraries refusal goes to its row, by the ticked row's position", () => {
  assert.match(page, /else if \(e instanceof ApiError && e\.field\?\.startsWith\("libraries\["\)\) setLibProblem\(\{ field: e\.field, message: e\.message \}\);/);
  assert.match(page, /libProblem && pos >= 0 && libProblem\.field\.startsWith\(`libraries\[\$\{pos\}\]\.`\)/);
});

test("leaving the page stops every folder-test wait, and each library's test has its own stop", () => {
  assert.match(page, /useEffect\(\(\) => \(\) => Object\.values\(stops\.current\)\.forEach\(\(c\) => c\.abort\(\)\), \[\]\);/);
  assert.match(page, /stops\.current\[libraryId\]\?\.abort\(\);\s*const stop = new AbortController\(\);\s*stops\.current\[libraryId\] = stop;/);
  assert.match(page, /\.then\(\(\) => api\.waitForPathTest\(id, libraryId, stop\.signal\)\)/);
});
