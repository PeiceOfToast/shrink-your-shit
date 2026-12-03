// The job page's put-back words on the real build: the Before and after tab's line and Size row, and the written path's
// mark. A source pin, like jobDetailProgress.test.ts: the page can't render in a node test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./JobDetail.tsx", import.meta.url), "utf8");

test("the Before and after tab says the original is back, and its Size row reads undone", () => {
  const src = page();
  assert.match(src, /Put back \{dayClock\(putBack\.at\)\}: the original is in place again, so none of these changes are on disk now\./);
  assert.match(src, /putBackSizesText\(Number\(r\.before\), r\.after == null \? null : Number\(r\.after\)\)/);
});

test("the written path is marked as removed by put back", () => {
  assert.match(page(), /\(removed by put back\)/);
});
