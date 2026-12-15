import { test } from "node:test";
import assert from "node:assert/strict";
import { JOBS } from "../api/fixtures/jobs.ts";
import { PUT_BACK_TEXT, jobResultText, jobResultTone, originalText, putBackSizesText } from "./job.ts";

const job = (id: string) => {
  const j = JOBS.find((x) => x.id === id);
  if (!j) throw new Error(`no fixture job ${id}`);
  return j;
};

test("a put-back job's result says the original is back, with no saving counted", () => {
  const j = job("j13");
  assert.ok(j.putBack, "the fixture is a put-back job");
  assert.equal(jobResultText(j), PUT_BACK_TEXT);
  assert.doesNotMatch(jobResultText(j), /smaller|freed/);
  assert.equal(jobResultTone(j), "", "calm, not the ok or bad colour");
});

test("the Summary's original line says the same words once the file is put back", () => {
  assert.equal(originalText({ action: "restored", until: null }), PUT_BACK_TEXT);
});

test("a put-back job's sizes read as undone, before then after", () => {
  assert.equal(putBackSizesText(1.3e9, 340e6), "was 1.3 GB → 340.0 MB, undone");
  assert.equal(putBackSizesText(1.3e9, null), "was 1.3 GB → —, undone");
});

test("a job that was not put back keeps its own saving text", () => {
  const j = job("j5");
  assert.equal(j.putBack, null);
  assert.match(jobResultText(j), /smaller · .* freed/);
  assert.equal(jobResultTone(j), "ok");
});
