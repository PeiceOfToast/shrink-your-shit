// Add worker and Waiting to join (page 10): the card shows the join command and waits for nothing; the mock's command
// and Remove refusal match the server's. The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getJoinCommand } from "../api/mockWorkers.ts";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("Add worker shows the join command and holds no code, expiry or wait", () => {
  const add = src("./AddWorker.tsx");
  assert.match(add, /useApi\(\(\) => api\.getJoinCommand\(\), \[\], \[\]\)/);
  assert.doesNotMatch(add, /createPairing|waitForJoinRequest|expiresAt|pairing_expired/);
  assert.match(add, /Run this on the new machine\. It installs syp and asks to join this server\./);
  assert.match(add, /Already root \(a fresh Debian container has no sudo\)\? Drop <code>sudo<\/code> from the line\./);
  // wget leads; the curl line sits under "Prefer curl?" and only renders when the server sends one (an older server sends none).
  assert.match(add, /\{curlCommand && \(/);
  assert.match(add, /<p className="muted">Prefer curl\?<\/p>/);
  assert.match(add, /<pre className="cmd">\{curlCommand\}<\/pre>/);
  assert.doesNotMatch(add, /Not root\? Put/);
  assert.match(add, /Its request will show under <b>Waiting to join<\/b>/);
  // No line from the server (address not a plain host:port): no command, no copy button, a sentence instead.
  assert.match(add, /\{join\.data && !join\.data\.command && \(/);
  assert.match(add, /This server listens on an IPv6 address, which can't go in a worker's command\./);
  assert.match(add, /start\n\s*the server with <code>-listen 0\.0\.0\.0:8484<\/code>/);
  // .note is a flex row: the whole sentence must be one flex item, or its text and <code> split into columns (qa-6014d0d-editor).
  assert.match(add, /<p className="note" role="status">\n\s*<span>\n\s*This server listens on an IPv6 address/);
  assert.doesNotMatch(add, /Open this page at the server's IP/);
  assert.match(add, /\{join\.data\?\.command && \(\n\s*<>\n\s*<p>Run this on the new machine\./);
});

test("with no curlCommand from an older server, the Prefer curl line is not rendered", () => {
  // The "Prefer curl?" text sits inside the curlCommand guard, so a missing field renders neither it nor the curl line.
  assert.match(src("./AddWorker.tsx"), /\{curlCommand && \(\s*<>\s*<p className="muted">Prefer curl\?<\/p>\s*<pre className="cmd">\{curlCommand\}<\/pre>/);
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

test("the mock's command is the server's golden one-liner, and Remove refuses this computer as the server does", async () => {
  const golden = JSON.parse(src("../../../internal/api/testdata/contract/worker-join-command.json"));
  assert.equal(golden.type, "JoinCommand");
  assert.deepEqual(await getJoinCommand(), golden.body);
  assert.match(golden.body.command, /^wget -nv -O- \S+ \| sudo sh -s -- --join \S+$/);
  assert.match(golden.body.curlCommand, /^curl -fsSL \S+ \| sudo sh -s -- --join \S+$/);
  const mock = src("../api/mockWorkers.ts");
  assert.match(mock, /if \(w\.local\) throw new ApiError\("local_worker", "This computer can't be removed\."\);/);
});

test("Waiting to join stays on its own line in Workers, so the list shows with Add worker closed", () => {
  const page = src("./Workers.tsx");
  // A standalone element, not inside {adding && …}: a mutation that gates it on the Add worker card must fail here.
  assert.match(page, /\n\s*<WaitingToJoin onAllowed=\{list\.reload\} \/>\n/);
  assert.doesNotMatch(page, /adding && <WaitingToJoin|adding &&\s*\(?\s*<WaitingToJoin/);
});

test("Waiting to join keeps the last list when a reload fails, and shows the load error above it", () => {
  const waiting = src("./WaitingToJoin.tsx");
  assert.match(waiting, /const \[last, setLast\] = useState<JoinRequest\[\]>\(\[\]\);/);
  assert.match(waiting, /const waiting = requests\.data \?\? last;/);
  assert.match(waiting, /\{requests\.error && <p className="err" role="alert">Can't load join requests\.<\/p>\}/);
});

test("Allow and Deny name the machine they answer, and Remove names its worker", () => {
  assert.match(src("./WaitingToJoin.tsx"), /aria-label=\{`Allow \$\{f\.title\}`\}/);
  assert.match(src("./WaitingToJoin.tsx"), /aria-label=\{`Deny \$\{f\.title\}`\}/);
  assert.match(src("./Workers.tsx"), /aria-label=\{`Remove \$\{w\.name\}`\}/);
});

test("Enter on a row opens the worker page only when the row itself has focus", () => {
  assert.match(src("./Workers.tsx"), /onKeyDown=\{\(e\) => \{ if \(e\.target === e\.currentTarget && e\.key === "Enter"\) \{ e\.preventDefault\(\); open\(\); \} \}\}/);
});

test("the Remove dialog says jobs when the worker runs more than one", () => {
  assert.match(src("./workerParts.tsx"), /w\.now\.length > 1 \? "Its running jobs go" : "Its running job goes"/);
});
