import { test } from "node:test";
import assert from "node:assert/strict";
import { workerUpdateLine } from "./workerUpdate.ts";

const at = "2026-12-06T20:00:00Z";

test("a worker waiting to update says it will update after its job", () => {
  assert.equal(workerUpdateLine({ update: { state: "waiting", to: "rebuild-851cc623", error: null, at } }), "Will update to rebuild-851cc623 after its job");
});

test("a worker updating says which build it is moving to", () => {
  assert.equal(workerUpdateLine({ update: { state: "updating", to: "rebuild-851cc623", error: null, at } }), "Updating to rebuild-851cc623…");
});

test("a failed update gives the server's sentence", () => {
  assert.equal(
    workerUpdateLine({ update: { state: "failed", to: "rebuild-851cc623", error: "This server has no build for darwin/arm64.", at } }),
    "Update failed: This server has no build for darwin/arm64.",
  );
});

test("a failed update with no sentence still says it failed", () => {
  assert.equal(workerUpdateLine({ update: { state: "failed", to: "rebuild-851cc623", error: null, at } }), "Update failed.");
});

test("no update in progress gives no line", () => {
  assert.equal(workerUpdateLine({ update: null }), null);
});
