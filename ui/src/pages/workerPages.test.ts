// The worker pages' source, pinned where the node tests can't render JSX: a refusal of one of the worker's own settings
// shows under its field, Add worker shows the not-yet sentence without a retry, and a disabled field looks disabled.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (rel: string) => readFileSync(new URL(rel, import.meta.url), "utf8");

test("a refused worker setting is routed to its field: hours is the only setting field", () => {
  const page = src("./WorkerPage.tsx");
  assert.match(page, /const SETTING_FIELDS = \["hours"\];/);
  assert.match(page, /e instanceof ApiError && e\.field && SETTING_FIELDS\.includes\(e\.field\)\) setFieldErr\(/);
  assert.match(page, /fieldErr\?\.field === "hours"/);
});

test("the encoder list: a refusal goes to its row (encoders[i]) or the section, and the old fields are gone", () => {
  const page = src("./WorkerPage.tsx");
  assert.match(page, /\(e\.field === "encoders" \|\| e\.field\.startsWith\("encoders\["\)\)\) setEncProblem\(/);
  assert.match(page, /const encProblemFamily = encIdx \? encSent\[Number\(encIdx\[1\]\)\]\?\.family : undefined;/);
  assert.doesNotMatch(page, /gpuSlots|primaryEncoder|w-gpu|w-enc"/);
  assert.match(page, /patch\.encoders = form\.encoders;/);
});

test("the encoders section: a failing family's files stepper is disabled, with its reason; the order buttons are named", () => {
  const page = src("./WorkerPage.tsx");
  assert.match(page, /disabled=\{failing\}/);
  assert.match(page, /\{failing && enc\.reason && /);
  assert.match(page, /aria-label=\{`Move \$\{enc\.label\} up`\}/);
  assert.match(page, /aria-label=\{`Move \$\{enc\.label\} down`\}/);
});

test("the encoders section: an untested family with slots says it gets no files, and the total counts only tested families", () => {
  const page = src("./WorkerPage.tsx");
  assert.match(page, /Not tested yet: it gets no files until a test passes\./);
  assert.match(page, /enc\.status === "untested" && row\.slots > 0/);
  assert.match(page, /countedTotal\(form\.encoders, w\.encoders\)/);
});

test("the encoders section: waiting words with no controls before the worker reports, a one-line note for remote workers, a total only on this computer", () => {
  const page = src("./WorkerPage.tsx");
  assert.match(page, /Waiting for this worker to report its encoders\./);
  assert.match(page, /This worker converts one file at a time\. The order sets which encoder it tries first\./);
  assert.match(page, /\{w\.local && \(\n\s+<div className="field">\n\s+<span className="lbl">Files at once<\/span>/);
});

test("Add worker shows a not-yet sentence without a Try now button", () => {
  const page = src("./AddWorker.tsx");
  assert.match(page, /join\.code === "not_yet" \? \(/);
  assert.match(page, /<p className="bad">\{join\.error\}<\/p>/);
});

test("a disabled field shows as disabled, like a disabled button", () => {
  assert.match(src("../styles/app.css"), /\.inp:disabled,\.sel:disabled\{cursor:not-allowed;/);
});
