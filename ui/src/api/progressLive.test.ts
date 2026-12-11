// The live progress store: frames are checked, the latest per job is kept, and subscribers hear each frame.
import assert from "node:assert/strict";
import { test } from "node:test";
import { clearLiveProgress, jobIdOf, liveProgress, liveWhileRunning, parseProgressFrame, resetLiveProgress, setLiveProgress, subscribeLiveProgress } from "./progressLive.ts";
import { progressLine } from "../format/job.ts";

test("a progress frame's data is read: a job id and a finite pct; anything else is dropped", () => {
  assert.equal(parseProgressFrame({ jobId: "j1", pct: 42, speed: 2.3, etaMs: null, fps: 38, encoder: "Intel Quick Sync", step: null })?.pct, 42);
  assert.equal(parseProgressFrame({ jobId: "j1" }), null, "no pct");
  assert.equal(parseProgressFrame({ pct: 5 }), null, "no job id");
  assert.equal(parseProgressFrame({ jobId: "j1", pct: NaN }), null, "NaN pct");
  assert.equal(parseProgressFrame("text"), null);
  assert.equal(parseProgressFrame(null), null);
});

test("the latest frame per job is what a card reads; a newer frame replaces it", () => {
  resetLiveProgress();
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 10 })!);
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 42, fps: 38 })!);
  assert.equal(liveProgress("j1")?.pct, 42);
  assert.equal(liveProgress("j1")?.fps, 38);
  assert.equal(liveProgress("j2"), undefined);
  resetLiveProgress();
});

test("subscribers hear each frame; after unsubscribe they do not", () => {
  resetLiveProgress();
  let calls = 0;
  const off = subscribeLiveProgress(() => {
    calls += 1;
  });
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 1 })!);
  off();
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 2 })!);
  assert.equal(calls, 1);
  resetLiveProgress();
});

test("a job.* frame clears its job's entry: a job that ends, or restarts, shows no live progress", () => {
  resetLiveProgress();
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 80 })!);
  setLiveProgress(parseProgressFrame({ jobId: "j2", pct: 10 })!);
  clearLiveProgress(jobIdOf({ jobId: "j1" })!);
  assert.equal(liveProgress("j1"), undefined, "the ended job's 80% is gone");
  assert.equal(liveProgress("j2")?.pct, 10, "other jobs keep theirs");
  resetLiveProgress();
});

test("clearing an entry that is not there tells no one", () => {
  resetLiveProgress();
  let calls = 0;
  const off = subscribeLiveProgress(() => {
    calls += 1;
  });
  clearLiveProgress("nobody");
  off();
  assert.equal(calls, 0);
});

test("live progress is read only while its job runs", () => {
  const frame = parseProgressFrame({ jobId: "j1", pct: 42 })!;
  assert.equal(liveWhileRunning("running", frame), frame);
  assert.equal(liveWhileRunning("done", frame), undefined);
  assert.equal(liveWhileRunning("failed", frame), undefined);
  assert.equal(liveWhileRunning("waiting", frame), undefined);
});

test("the job id of a job.* frame comes from its data; a frame without one has none", () => {
  assert.equal(jobIdOf({ jobId: "j7", message: "done" }), "j7");
  assert.equal(jobIdOf({ jobId: null }), null);
  assert.equal(jobIdOf(null), null);
});

test("a field of the wrong kind becomes null for that field; the frame is kept when its job and pct are good", () => {
  const f = parseProgressFrame({ jobId: "j1", pct: 42, speed: "fast", etaMs: NaN, fps: Infinity, encoder: 7, step: "Video" })!;
  assert.equal(f.jobId, "j1");
  assert.equal(f.pct, 42);
  assert.equal(f.speed, null);
  assert.equal(f.etaMs, null);
  assert.equal(f.fps, null);
  assert.equal(f.encoder, null);
  assert.equal(f.step, null);
});

test("a step must carry a finite index and count and a name; a partial step is null", () => {
  const good = parseProgressFrame({ jobId: "j1", pct: 1, step: { index: 2, count: 3, name: "Audio" } })!;
  assert.deepEqual(good.step, { index: 2, count: 3, name: "Audio" });
  const partial = parseProgressFrame({ jobId: "j1", pct: 1, step: { index: 2, name: "Audio" } })!;
  assert.equal(partial.step, null);
});

test("a string speed never reaches the detail line's arithmetic: the line is built without it", () => {
  const f = parseProgressFrame({ jobId: "j1", pct: 5, speed: "2.3", fps: 30 })!;
  assert.equal(f.speed, null);
  assert.equal(progressLine(f, null), null); // fps is not on the dashboard line any more
});

test("a reset tells the subscribers when it cleared something; a reset of an empty store tells no one", () => {
  resetLiveProgress();
  let calls = 0;
  const off = subscribeLiveProgress(() => {
    calls += 1;
  });
  setLiveProgress(parseProgressFrame({ jobId: "j1", pct: 5 })!);
  assert.equal(calls, 1);
  resetLiveProgress();
  assert.equal(calls, 2, "the reset that cleared j1 notifies");
  assert.equal(liveProgress("j1"), undefined);
  resetLiveProgress();
  assert.equal(calls, 2, "a reset of an empty store does not notify");
  off();
});
