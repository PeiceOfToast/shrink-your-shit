import { test } from "node:test";
import assert from "node:assert/strict";
import { formatBytes, formatCount, formatGB, formatPct } from "./format.ts";

test("formatCount groups thousands", () => {
  assert.equal(formatCount(1284), "1,284");
  assert.equal(formatCount(4812), "4,812");
});

test("formatGB keeps one decimal", () => {
  assert.equal(formatGB(36.44), "36.4 GB");
});

test("formatBytes rounds large sizes", () => {
  assert.equal(formatBytes(412e9), "412 GB");
  assert.equal(formatBytes(61e9), "61 GB");
});

test("formatPct rounds to a whole percent with a no-break space before the %", () => {
  assert.equal(formatPct(16.405), "16\u00A0%");
  assert.equal(formatPct(0), "0\u00A0%");
  assert.equal(formatPct(99.6), "100\u00A0%");
});
