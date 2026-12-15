// The pages' signed totals and the replaced-bigger bar, on the real build. Source pins, like dashboardReal.test.ts.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const read = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("the Dashboard's totals print a negative as an increase, and a negative day gets a tooltip", () => {
  const src = read("./Dashboard.tsx");
  assert.match(src, /\{formatSignedGB\(o\.freed\.totalBytes\)\}/);
  assert.match(src, /\{o\.avgShrink\.pct < 0 \? "" : " smaller"\}/);
  assert.match(src, /tip=\{\(i\) => savedTip\(o\.series\.days\[i\]\)\}/);
});

test("the Bars draw a negative day as no bar; its tooltip says bigger that day (dayTip.test.ts pins the text)", () => {
  const bars = read("../ui/Bars.tsx");
  assert.match(bars, /if \(first < 0\) continue;/);
  assert.match(read("../format/dayTip.ts"), /bigger that day/);
});

test("the library panel's saved figure prints a negative as an increase, like the Libraries list", () => {
  const src = read("./LibraryPanel.tsx");
  assert.match(src, /L\.savedBytes !== 0 \? formatSignedGB\(L\.savedBytes\) : "—"/);
  assert.doesNotMatch(src, /L\.savedBytes > 0/);
});

test("the job page's bar is full and neutral for a replaced-bigger file", () => {
  const src = read("./JobDetail.tsx");
  assert.match(src, /const replacedBigger = d\.job\.result\.outcome === "bigger_replaced";/);
  // One bar mechanism: sizeBar takes the flag, and the bar uses rebuild's undone class (no second neutral class).
  // The fifth argument says whether this run left the original in place, so the label doesn't say "Replaced" then.
  assert.match(src, /sizeBar\(d\.sizeBeforeBytes, d\.sizeAfterBytes, d\.putBack != null, d\.job\.result\.outcome === "bigger_replaced", d\.job\.result\.originalLeftInPlace === true\)/);
  assert.doesNotMatch(src, /jd-bar\$\{replacedBigger/);
});
