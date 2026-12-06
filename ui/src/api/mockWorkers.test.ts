import { test } from "node:test";
import assert from "node:assert/strict";
import { allowJoinRequest, denyJoinRequest, drainAllWorkers, FINISH_MS, getWorkers, getWorker, listJoinRequests, pauseWorker, removeWorker, startAllWorkers, workersSwitch } from "./mockWorkers.ts";
import { ApiError } from "./errors.ts";
import { getJobs, getSummary } from "./mock.ts";
import { SUMMARY } from "./fixtures/index.ts";

test("draining turns the switch off and counts the files still finishing", async () => {
  await drainAllWorkers();
  assert.deepEqual(workersSwitch(), { paused: true, finishing: SUMMARY.converting.running });
  const list = await getWorkers();
  assert.ok(list.length > 0);
  assert.ok(list.every((w) => w.pausedGlobally === true));
  const s = await getSummary();
  assert.equal(s.workers.paused, true);
  assert.equal(s.workers.finishing, SUMMARY.converting.running);
  assert.equal(s.converting.running, SUMMARY.converting.running);
  await startAllWorkers();
});

test("starting the switch again clears the finishing count and resumes every worker", async () => {
  await drainAllWorkers();
  await startAllWorkers();
  assert.deepEqual(workersSwitch(), { paused: false, finishing: 0 });
  const list = await getWorkers();
  assert.ok(list.every((w) => w.pausedGlobally === false));
  const s = await getSummary();
  assert.equal(s.workers.paused, false);
  assert.equal(s.workers.finishing, 0);
});

test("a worker running two files lists both in Now, in the order they began", async () => {
  const busy = (await getWorkers()).find((w) => w.now.length === 2);
  assert.ok(busy, "the mock has a worker on two files");
  assert.deepEqual(busy.now.map((n) => n.jobId), ["j1", "j3"]);
});

test("when the finishing files are done, no worker still shows a file in Now", async () => {
  assert.ok((await getWorkers()).some((w) => w.now.length > 0), "the mock has a worker on a file");
  await drainAllWorkers();
  assert.ok((await getWorkers()).some((w) => w.now.length > 0), "still finishing: the files show");
  await new Promise((resolve) => setTimeout(resolve, FINISH_MS + 200));
  assert.equal((await getWorkers()).filter((w) => w.now.length > 0).length, 0);
  await startAllWorkers();
});

test("when the finishing files are done, a worker's recent jobs show no running job", async () => {
  const job = (await getJobs({ state: "running" })).items[0];
  assert.ok(job, "the mock has a running job");
  const w = (await getWorkers()).find((x) => x.name === job.worker);
  assert.ok(w, "the running job's worker is in the list");
  assert.ok((await getJobs({ worker: w.id })).items.some((j) => j.state === "running"), "running before the drain");
  await drainAllWorkers();
  assert.ok((await getJobs({ worker: w.id })).items.some((j) => j.state === "running"), "still finishing: the job runs");
  await new Promise((resolve) => setTimeout(resolve, FINISH_MS + 200));
  const after = await getJobs({ worker: w.id });
  assert.equal(after.items.filter((j) => j.state === "running").length, 0);
  await startAllWorkers();
});

test("a worker paused by hand stays paused through a global drain and start", async () => {
  const target = (await getWorkers()).find((w) => w.state !== "offline");
  assert.ok(target, "the mock has an online worker");
  await pauseWorker(target.id, false);
  await drainAllWorkers();
  await startAllWorkers();
  const after = await getWorker(target.id);
  assert.equal(after.paused, true, "the worker's own pause holds");
  assert.equal(after.pausedGlobally, false);
});

test("the fixtures show one worker waiting to update and one whose update failed", async () => {
  const list = await getWorkers();
  assert.equal(list.find((w) => w.id === "nas-box")?.update?.state, "waiting");
  assert.equal(list.find((w) => w.id === "garage-pc")?.update?.state, "failed");
});

// The user's bug: two machines ask to join; allowing one must not hide the other. The list is the page's only source.
// The mock's requests are join-2 (listed first, newest) and join-1. These tests run in order and share the mock's state.
test("two join requests: allowing one leaves the other listed and still allowable", async () => {
  assert.deepEqual((await listJoinRequests()).map((r) => r.id), ["join-2", "join-1"]);
  await allowJoinRequest("join-2");
  assert.deepEqual((await listJoinRequests()).map((r) => r.id), ["join-1"]);
});

test("deny takes the request off the waiting list", async () => {
  await denyJoinRequest("join-1");
  assert.deepEqual(await listJoinRequests(), []);
});

test("answering a request twice gives the server's 409 sentence, and an unknown one 404", async () => {
  await assert.rejects(denyJoinRequest("join-1"), (e: unknown) => e instanceof ApiError && e.code === "join_request_answered" && e.message === "That request was already answered.");
  await assert.rejects(allowJoinRequest("nope"), (e: unknown) => e instanceof ApiError && e.code === "join_not_found");
});

test("Remove takes an online remote worker, and refuses this computer", async () => {
  const online = (await getWorkers()).find((w) => !w.local && w.state !== "offline");
  assert.ok(online, "the fixtures have an online remote worker");
  await removeWorker(online.id);
  assert.ok(!(await getWorkers()).some((w) => w.id === online.id));
  await assert.rejects(removeWorker("this-computer"), (e: unknown) => e instanceof ApiError && e.code === "local_worker");
});
