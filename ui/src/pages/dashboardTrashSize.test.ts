import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { sizeText } from "../format/job.ts";

const dash = readFileSync(new URL("./Dashboard.tsx", import.meta.url), "utf8");

// A first-pass screenshot read "0 GB in the trash" with 8 originals (about 300 MB) in it: whole GB rounded it away.
test("the trash total uses the one size rule, so a few hundred MB never reads as 0 GB", () => {
  assert.match(dash, /\{sizeText\(o\.freed\.inTrashBytes\)\} in the trash/);
  assert.doesNotMatch(dash, /formatBytes\(o\.freed\.inTrashBytes\)/);
  assert.equal(sizeText(300_000_000), "300.0 MB");
  assert.equal(sizeText(0), "0 B");
});
