import assert from "node:assert/strict";
import { test } from "node:test";
import { workerWhere } from "./workerWhere.ts";

test("a joined worker shows its hostname beside its address, under its Worker-NNN name", () => {
  assert.equal(workerWhere({ local: false, hostname: "Den PC", address: "10.10.2.52" }), "Den PC · 10.10.2.52");
});

test("this computer, and a worker with no hostname (paired before #1073)", () => {
  assert.equal(workerWhere({ local: true, hostname: "", address: "" }), "this computer");
  assert.equal(workerWhere({ local: false, hostname: "", address: "10.10.2.30" }), "10.10.2.30");
});
