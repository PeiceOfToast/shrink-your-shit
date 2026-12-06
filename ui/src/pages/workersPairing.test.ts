// Add worker and Waiting to join (page 10): the card shows the join command and waits for nothing; the mock's command
// and Remove refusal match the server's. The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("Add worker shows the join command and holds no code, expiry or wait", () => {
  const add = src("./AddWorker.tsx");
  assert.match(add, /useApi\(\(\) => api\.getJoinCommand\(\), \[\], \[\]\)/);
  assert.doesNotMatch(add, /createPairing|waitForJoinRequest|expiresAt|pairing_expired/);
  assert.match(add, /Its request will show under <b>Waiting to join<\/b>/);
});

test("Waiting to join reads its own list, on the join-requests view, not from the Add worker card", () => {
  const waiting = src("./WaitingToJoin.tsx");
  assert.match(waiting, /useApi\(\(\) => api\.listJoinRequests\(\), \[\], \["join-requests"\]\)/);
  assert.match(waiting, /onClick=\{\(\) => answer\(r, true\)\}/);
  assert.match(waiting, /onClick=\{\(\) => answer\(r, false\)\}/);
});

test("Workers mounts Waiting to join above the list, and the list reloads when a request is allowed", () => {
  const page = src("./Workers.tsx");
  assert.match(page, /<WaitingToJoin onAllowed=\{list\.reload\} \/>/);
  assert.ok(page.indexOf("<WaitingToJoin") < page.indexOf("<section className=\"card\" style"));
});

test("Remove is offered on every remote row and the worker page, and not on this computer", () => {
  const page = src("./Workers.tsx");
  assert.match(page, /\{!w\.local && \([\s\S]*?Remove[\s\S]*?\)\}/);
  assert.match(src("./WorkerPage.tsx"), /\{!w\.local && \(\s*<button type="button" className="btn bad sm" onClick=\{\(\) => setDialog\("remove"\)\}/);
});

test("the mock's command is the one the page shows, and Remove refuses this computer as the server does", () => {
  const mock = src("../api/mockWorkers.ts");
  assert.match(mock, /command: "syp worker install --join 10\.10\.2\.201:8484"/);
  assert.match(mock, /if \(w\.local\) throw new ApiError\("local_worker", "This computer can't be removed\."\);/);
});
