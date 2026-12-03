// Add worker (page 10, #992 real build): the wait is waited on again after a dropped connection, an expired code shows
// the server's sentence with a new-code button, and the mock's command and Remove refusal match the server's. The page
// can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("the join-request wait is tried again only when the server cannot be reached, after 3 s", () => {
  const page = src("./AddWorker.tsx");
  assert.match(page, /if \(!\(e instanceof ApiError && e\.code === "unreachable"\)\) \{\s*setErr\(errorText\(e\)\);\s*return;\s*\}\s*again = setTimeout\(wait, 3000\);/);
});

test("a server answer on the wait that is not an expiry stops the wait and shows its sentence", () => {
  const page = src("./AddWorker.tsx");
  // The order matters: the expiry branch, then the stop for any other server answer, then the retry for unreachable.
  assert.match(page, /if \(e instanceof ApiError && e\.code === "pairing_expired"\) \{[\s\S]*?\}\s*if \(!\(e instanceof ApiError && e\.code === "unreachable"\)\) \{\s*setErr\(errorText\(e\)\);\s*return;/);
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

// A pairing frame must not mint a new code: the code comes from a POST, so the page loads it on open and on "Make a new
// code" only (no view). A reload on the frame dropped the wait on the old code (review2, live pages).
test("Add worker's code is minted on open and by its new-code button, never by a frame", () => {
  const add = src("./AddWorker.tsx");
  assert.match(add, /useApi\(\(\) => api\.createPairing\(\), \[\], \[\], \{ resync: false \}\)/);
  assert.match(add, /const newCode = \(\) => \{[\s\S]*?pair\.reload\(\);/);
});
