// The dashboard on the real build: no sample text and no fake zeros (walkthrough findings 3 and 5). The page can't render in
// a node test: source pins, each red when its line is removed.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./Dashboard.tsx", import.meta.url), "utf8");

test("the pace sentence takes its number from the overview, in words, and is left out before any conversion", () => {
  const src = page();
  assert.match(src, /\{o\.avgShrink\.secPerGB > 0 && \(/);
  assert.match(src, /About <b>\{paceWords\(o\.avgShrink\.secPerGB\)\}<\/b> of converting per GB on this computer/);
  assert.doesNotMatch(src, /2 min 10 s/, "the literal sample pace is gone");
  assert.match(src, /import \{ paceLabel, paceWords \} from "\.\.\/format\/pace\.ts";/);
});

test("before any conversion the Avg shrink tile shows a dash and 'No conversions this week', not zeros", () => {
  const src = page();
  assert.match(src, /\{o\.avgShrink\.secPerGB === 0 \? \(/);
  assert.match(src, /<span className="v ">—<\/span>\s*\n\s*<span className="d">No conversions this week<\/span>/);
});

test("Failed 24 h shows its percentage only when there were jobs in the last 24 hours", () => {
  assert.match(page(), /o\.last24h\.done \+ o\.last24h\.skipped \+ o\.last24h\.failed > 0 && <span className="d">\{o\.failed24h\.pct\} %<\/span>/);
});

test("Freed keeps its real zero", () => {
  assert.match(page(), /formatGB\(o\.freed\.totalBytes \/ 1e9\)/);
});
