// The job panel's running line on the real build: a whole percent, or the words until there is a real one (never "0%").
// A source pin, like dashboardReal.test.ts: the page can't render in a node test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./JobDetail.tsx", import.meta.url), "utf8");

test("the running line prints a whole percent with formatPct, or the progressPill words, and never a raw percent", () => {
  const src = page();
  assert.doesNotMatch(src, /job\.progress\?\.pct \?\? 0\}%/, "the raw float percent is gone");
  assert.match(src, /const shownPct = job\?\.progress \? pctShown\(job\.progress\.pct\) : 0;/);
  // The percent, the pass of a two-pass encode (left out for one pass), then the time left.
  assert.match(src, /\{shownPct > 0 \? \[formatPct\(shownPct\), passText\(job\.progress\), timeLeft\(d\.timeLeftMs\) \?\? "—"\]\.filter\(Boolean\)\.join\(" · "\) : progressPill\(job\)\}/);
});
