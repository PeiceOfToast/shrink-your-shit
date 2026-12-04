import { test } from "node:test";
import assert from "node:assert/strict";
import { olderBuildLine } from "./workerBuild.ts";

test("a worker on another build gets the line, with both builds named", () => {
  assert.equal(
    olderBuildLine({ version: "rebuild-7f3a2c10", serverVersion: "rebuild-851cc623", olderBuild: true }),
    "Not the server's version (rebuild-7f3a2c10; server is rebuild-851cc623): update this worker.",
  );
});

test("a worker on the server's build gets no line", () => {
  assert.equal(olderBuildLine({ version: "rebuild-851cc623", serverVersion: "rebuild-851cc623", olderBuild: false }), null);
});

test("a worker with no known build yet gets no line, even when olderBuild says so", () => {
  assert.equal(olderBuildLine({ version: null, serverVersion: "rebuild-851cc623", olderBuild: true }), null);
});
