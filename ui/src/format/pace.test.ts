// The pace in words rounds the total seconds once, so the seconds never read 60 (review-975), and it is never a clock
// form like "798:01" (sweep-6014d0d P2-2).
import assert from "node:assert/strict";
import { test } from "node:test";
import { paceWords } from "./pace.ts";

test("the pace in words rounds the whole seconds, so 59.6 s is 1 min, not 0 min 60 s", () => {
  assert.equal(paceWords(59.6), "1 min 0 s");
  assert.equal(paceWords(119.6), "2 min 0 s");
  assert.equal(paceWords(130), "2 min 10 s");
});

test("under a minute it is seconds only; from an hour it is hours and minutes", () => {
  assert.equal(paceWords(42), "42 s");
  assert.equal(paceWords(0), "0 s");
  assert.equal(paceWords(3599.6), "1 h 0 min");
  assert.equal(paceWords(47_881), "13 h 18 min"); // the sweep's 798:01
});
