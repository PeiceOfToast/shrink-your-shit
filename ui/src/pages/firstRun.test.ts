// The first run asks for the password only; the Dashboard asks for the first library when there is none.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const start = readFileSync(new URL("./Start.tsx", import.meta.url), "utf8");
const dashboard = readFileSync(new URL("./Dashboard.tsx", import.meta.url), "utf8");

test("first run sends the password only: no library, no starter", () => {
  assert.match(start, /api\.postSetup\(\{ account: \{ password \} \}\)/);
  assert.doesNotMatch(start, /library:/);
  assert.doesNotMatch(start, /starter/);
});

test("first run has no library step, no starter picker, no folder field, no starter load", () => {
  assert.doesNotMatch(start, /<LibrarySource/);
  assert.doesNotMatch(start, /getStarters|getStarter\(/);
  assert.doesNotMatch(start, /id="st-lib"|id="st-starter"|id="st-name"/);
  assert.match(start, /id="st-pw"/);
});

test("an empty Dashboard shows one card, 'Add your first library', whose button goes to Libraries > Add", () => {
  assert.match(dashboard, /<h2>Add your first library<\/h2>/);
  assert.match(dashboard, /to="\/libraries\?add=1"/);
  assert.doesNotMatch(dashboard, /Add a library to start/);
});
