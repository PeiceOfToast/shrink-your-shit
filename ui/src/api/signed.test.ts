import { test } from "node:test";
import assert from "node:assert/strict";
import { formatPct, formatSignedGB } from "./format.ts";

test("a total of zero, a saving and a negative total read as zero, a saving, and an increase", () => {
  assert.equal(formatSignedGB(0), "0.0 GB");
  assert.equal(formatSignedGB(5.9e9), "5.9 GB");
  assert.equal(formatSignedGB(-0.34e9), "0.3 GB bigger");
});

test("a negative percent reads as an increase, never a minus sign", () => {
  assert.equal(formatPct(3.4), "3 %");
  assert.equal(formatPct(-3.4), "3 % bigger");
  assert.doesNotMatch(formatPct(-3.4), /-/);
});
