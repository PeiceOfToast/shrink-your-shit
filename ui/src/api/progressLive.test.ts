// The live progress store: frames are checked, the latest per job is kept, and subscribers hear each frame.
import assert from "node:assert/strict";
import { test } from "node:test";
import { liveProgress, parseProgressFrame, resetLiveProgress, setLiveProgress, subscribeLiveProgress } from "./progressLive.ts";

test("a progress frame's data is read: a job id and a finite pct; anything else is dropped", () => {
  assert.equal(parseProgressFrame({ jobId: "j1", pct: 42, speed: 2.3, etaMs: null, fps: 38, encoder: "Intel QSV", step: null })?.pct, 42);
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
