import { test } from "node:test";
import assert from "node:assert/strict";
import { holdingBackLine } from "./holdingBack.ts";

const MESSAGE = "Not taking work: 1.2 GB free on /data/work, below the 2.0 GB it keeps free.";

test("no holdingBack means no line", () => {
  assert.equal(holdingBackLine(null), null);
  assert.equal(holdingBackLine(undefined), null);
});

test("the server's message is shown as written, not rewritten", () => {
  assert.equal(holdingBackLine({ code: "low_disk", message: MESSAGE }), MESSAGE);
});

test("a code this build does not know still shows its message", () => {
  assert.equal(holdingBackLine({ code: "some_new_reason", message: "Not taking work: a reason this build has no words for." }), "Not taking work: a reason this build has no words for.");
});
