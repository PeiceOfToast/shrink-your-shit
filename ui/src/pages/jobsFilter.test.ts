// Jobs Filter: the mock answers the list's filters the way the server does (contract golden jobs-list-filtered.json),
// and the page keeps the filters in its URL. The page can't render in a node test, so its checks are source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getJobs } from "../api/mock.ts";
import { ApiError } from "../api/errors.ts";
import { JOBS } from "../api/fixtures/jobs.ts";
import { listQuery } from "./jobsFilterQuery.ts";

test("the query keeps the state and every filter that is set, and nothing else", () => {
  assert.equal(listQuery("all", { library: "", workflow: "", worker: "", from: "", to: "" }), "");
  assert.equal(listQuery("done", { library: "", workflow: "", worker: "", from: "", to: "" }), "?state=done");
  assert.equal(
    listQuery("all", { library: "movies", workflow: "", worker: "local", from: "2026-11-01", to: "" }),
    "?library=movies&worker=local&from=2026-11-01",
  );
});

test("a worker filter lists only that worker's jobs, and the counts follow it", async () => {
  const page = await getJobs({ state: "done", worker: "local" });
  assert.ok(page.items.length > 0);
  for (const j of page.items) {
    assert.equal(j.state, "done");
    assert.equal(j.worker, "This computer");
  }
  // The counts follow the worker filter, but not the state tab: "all" is the worker's jobs in every state.
  const byWorker = await getJobs({ worker: "local" });
  assert.equal(page.counts.all, byWorker.counts.all);
  assert.equal(byWorker.counts.all, byWorker.items.length);
});

test("a library filter keeps its jobs and an unknown id lists nothing, without an error", async () => {
  const movies = await getJobs({ library: "movies" });
  assert.ok(movies.items.length > 0);
  for (const j of movies.items) assert.equal(j.library, "Movies");
  const none = await getJobs({ library: "no-such-library" });
  assert.deepEqual(none.items, []);
});

test("a day is inclusive on queuedAt, and from after to is refused on from", async () => {
  const withDay = JOBS.find((j) => j.queuedAt);
  assert.ok(withDay?.queuedAt);
  const day = withDay.queuedAt.slice(0, 10);
  const one = await getJobs({ from: day, to: day });
  assert.ok(one.items.some((j) => j.id === withDay.id));
  await assert.rejects(getJobs({ from: "2026-12-01", to: "2026-11-01" }), (e: unknown) => {
    assert.ok(e instanceof ApiError);
    assert.equal(e.code, "invalid_request");
    assert.equal(e.field, "from");
    return true;
  });
  await assert.rejects(getJobs({ from: "2026-13-40" }), (e: unknown) => {
    assert.ok(e instanceof ApiError);
    assert.equal(e.field, "from");
    return true;
  });
});

test("the state tab does not change the counts under a library filter", async () => {
  const all = await getJobs({ library: "movies" });
  const done = await getJobs({ state: "done", library: "movies" });
  assert.equal(done.counts.all, all.counts.all);
  assert.equal(done.counts.done, all.counts.done);
});

test("the page keeps its filters in the URL, shows chips and a counts note, and reads the server's refusal", () => {
  const jobs = readFileSync(new URL("./Jobs.tsx", import.meta.url), "utf8");
  assert.match(jobs, /aria-expanded=\{filters\.open\}/);
  assert.match(jobs, /role="group" aria-label="Filter jobs"/);
  assert.match(jobs, /aria-label=\{`Remove filter \$\{c\.label\}`\}/);
  assert.match(jobs, /The counts in the tabs follow these filters, not the tab you are on\./);
  assert.match(jobs, /worker: f\.worker \|\| undefined/);
  assert.match(jobs, /to=\{`\/jobs\$\{listQuery\(t\.key, f\)\}`\}/);
  assert.match(jobs, /page\.code === "invalid_request"/);
  assert.match(jobs, /if \(e\.key === "Escape" && open\)/);
});
