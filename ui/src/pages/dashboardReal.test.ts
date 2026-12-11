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
  assert.match(src, /import \{ paceWords \} from "\.\.\/format\/pace\.ts";/);
});

test("before any conversion the Avg shrink tile shows a dash and 'No conversions this week', not zeros", () => {
  const src = page();
  assert.match(src, /\{o\.avgShrink\.secPerGB === 0 \? \(/);
  assert.match(src, /<span className="v ">—<\/span>\s*\n\s*<span className="d">No conversions this week<\/span>/);
});

test("Failed 24 h shows its percentage only when there were jobs in the last 24 hours", () => {
  assert.match(page(), /o\.last24h\.done \+ o\.last24h\.skipped \+ o\.last24h\.failed > 0 && <span className="d">\{formatPct\(o\.failed24h\.pct\)\}<\/span>/);
});

test("Freed keeps its real zero", () => {
  assert.match(page(), /formatSignedGB\(o\.freed\.totalBytes\)/);
});

// The time under the % is labelled as the time to convert, so it is not read as part of the shrink figure (qa-final item 7),
// and it is in words, not a clock form like "798:01" (sweep-6014d0d P2-2).
test("the Avg shrink tile says what its time is: per GB to convert, in words", () => {
  assert.match(page(), /<span className="d">\{paceWords\(o\.avgShrink\.secPerGB\)\} per GB to convert<\/span>/);
  assert.doesNotMatch(page(), /paceLabel/);
});
