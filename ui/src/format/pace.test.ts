// The pace helpers round the total seconds once, so the seconds never read 60 (review-975).
import assert from "node:assert/strict";
import { test } from "node:test";
import { paceLabel, paceWords } from "./pace.ts";

test("the pace in words rounds the whole seconds, so 59.6 s is 1 min, not 0 min 60 s", () => {
  assert.equal(paceWords(59.6), "1 min 0 s");
  assert.equal(paceWords(119.6), "2 min 0 s");
  assert.equal(paceWords(130), "2 min 10 s");
  assert.equal(paceWords(0), "0 min 0 s");
});

test("the tile's pace rounds the same way: 59.6 s is 1:00, never 0:60", () => {
  assert.equal(paceLabel(59.6), "1:00");
  assert.equal(paceLabel(130), "2:10");
});
