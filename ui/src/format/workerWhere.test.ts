import assert from "node:assert/strict";
import { test } from "node:test";
import { workerWhere } from "./workerWhere.ts";

test("a joined worker shows its hostname beside its address, under its Worker-NNN name", () => {
  assert.equal(workerWhere({ local: false, hostname: "Den PC", address: "192.168.1.20" }), "Den PC · 192.168.1.20");
});

test("this computer, and a worker with no hostname (paired before #1073)", () => {
  assert.equal(workerWhere({ local: true, hostname: "", address: "" }), "this computer");
  assert.equal(workerWhere({ local: false, hostname: "", address: "192.168.1.30" }), "192.168.1.30");
});
