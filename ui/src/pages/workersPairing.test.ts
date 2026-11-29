// Add worker (page 10, #992 real build): the wait is waited on again after a dropped connection, an expired code shows
// the server's sentence with a new-code button, and the mock's command and Remove refusal match the server's. The page
// can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("the join-request wait is tried again after a failure that is not an expired code", () => {
  const page = src("./AddWorker.tsx");
  assert.match(page, /if \(e instanceof ApiError && e\.code === "pairing_expired"\) \{\s*setExpired\(e\.message\);\s*return;\s*\}\s*again = setTimeout\(wait, 3000\);/);
});

test("an expired code shows the server's sentence and a button that makes a new code", () => {
  const page = src("./AddWorker.tsx");
  assert.match(page, /\{expired && \(\s*<p className="bad">\{expired\} <button type="button" className="btn sm" onClick=\{newCode\}>Make a new code<\/button><\/p>/);
  assert.match(page, /const newCode = \(\) => \{\s*setExpired\(null\);\s*setRequest\(null\);\s*pair\.reload\(\);/);
});

test("the mock's command is the one the real code prints, and Remove refuses this computer as the server does", () => {
  const mock = src("../api/mockWorkers.ts");
  assert.match(mock, /command: "syp worker --join 10\.10\.2\.201:8484 4821-067"/);
  assert.match(mock, /if \(w\.local\) throw new ApiError\("local_worker", "This computer can't be removed\."\);/);
});
