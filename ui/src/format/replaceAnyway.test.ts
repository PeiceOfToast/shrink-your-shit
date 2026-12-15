import { test } from "node:test";
import assert from "node:assert/strict";
import { JOBS } from "../api/fixtures/jobs.ts";
import { jobResultText, jobResultTone, replacedBiggerText } from "./job.ts";

const job = (id: string) => {
  const j = JOBS.find((x) => x.id === id);
  if (!j) throw new Error(`no fixture job ${id}`);
  return j;
};

test("a replaced-bigger job says it was replaced, by how much, and that the user chose it", () => {
  assert.equal(
    jobResultText(job("j14")),
    "Replaced; the new file is 120.0 MB bigger (you chose to replace anyway)",
  );
  assert.equal(replacedBiggerText(1e9, null), "Replaced (you chose to replace anyway)");
});

test("a replaced-bigger job is calm, not an error and not a saving colour", () => {
  assert.equal(jobResultTone(job("j14")), "");
});
