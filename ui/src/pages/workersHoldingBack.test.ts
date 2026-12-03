// The Workers list says why a worker takes no work when the server reports holdingBack (a line under its state).
// A source pin, like dashboardReal.test.ts: the page can't render in a node test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const page = () => readFileSync(new URL("./Workers.tsx", import.meta.url), "utf8");

test("the Workers list shows the holdingBack message under the worker's state, and nothing when it is null", () => {
  assert.match(page(), /\{w\.holdingBack && <div className="muted sm">\{w\.holdingBack\.message\}<\/div>\}/);
});
