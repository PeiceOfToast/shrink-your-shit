// Every mock function needs a real twin, or an entry in MOCK_ONLY with the reason it stays mock-only. The overlay in
// index.ts keeps the mock for any name no real module exports, so a missing twin shows sample data on a real server.
// Caveats, from review: the test checks names, not behaviour. A helper exported under a mock's name in any real/ module
// counts as that function's twin, and a notYet stub counts as real. So a stub passes here; the page still shows its sentence.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync } from "node:fs";
import * as mock from "./mock.ts";

const MOCK_ONLY: Record<string, string> = {
  // The server removed the code routes (workers-join-request); Add worker moves to getJoinCommand in the page PR (#1087),
  // which deletes these two.
  createPairing: "removed server route: Add worker's old code, until the page PR moves to getJoinCommand",
  waitForJoinRequest: "removed server route: Add worker's old wait, until the page PR lists join requests",
  // Helpers the mock uses inside itself. Pages do not call them.
  answersToFlow: "mock helper: builds a flow from the guided answers",
  assertThreeSteps: "mock helper: checks a flow has its three steps",
  checkFlow: "mock helper: the flow check the mock's validate answers with",
  createWorkflowRow: "mock helper: the mock's workflow table",
  peekWorkflowRow: "mock helper: the mock's workflow table",
  updateWorkflowRow: "mock helper: the mock's workflow table",
  publishedFlowOf: "mock helper: the published flow the mock's workflow table holds",
  linesFor: "mock helper: the workflow summary lines the mock builds for a flow",
  keepOriginalsDaysNow: "mock helper: the sample keep-originals days the workflow lines read",
  startEncoderTest: "mock helper: starts the sample encoder test the mock's test route answers with",
  clearLibraries: "mock helper: the mock's library table (dev state)",
  currentLibraries: "mock helper: the mock's library table (dev state)",
  insertLibrary: "mock helper: the mock's library table (dev state)",
  currentToken: "mock helper: the token the mock's sign-in checks",
  restoreCanRetry: "client-side rule for Trash (no server call)",
  workerName: "mock helper: the mock's worker table",
  workersTaking: "mock helper: the mock's worker table",
  workersSwitch: "mock helper: the mock's all-workers switch state",
  healthFailing: "mock helper: the sample health state the red dot reads",
  getSeenAt: "mock helper: the sample log's seen counter",
  getSeenSeq: "mock helper: the sample log's seen counter",
  newErrorCount: "mock helper: the sample log's new-errors count",
  // Mock-only dev controls: the state switcher, and the host view of GET /shares that the tests set.
  getForcedState: "mock-only dev control: the state switcher",
  setForcedState: "mock-only dev control: the state switcher",
  onForcedStateChange: "mock-only dev control: the state switcher",
  setSharesHostMode: "mock-only dev control: the host view of GET /shares, set by the shares test",
};

test("every mock function has a real twin, or is named in MOCK_ONLY with its reason", async () => {
  const real = new Set<string>();
  for (const f of readdirSync(new URL("./real/", import.meta.url))) {
    if (!f.endsWith(".ts") || f.endsWith(".test.ts")) continue;
    for (const k of Object.keys(await import(`./real/${f}`))) real.add(k);
  }
  const fns = Object.keys(mock).filter((k) => typeof (mock as Record<string, unknown>)[k] === "function");
  const unnamed = fns.filter((k) => !real.has(k) && !(k in MOCK_ONLY));
  assert.deepEqual(unnamed, [], "mock functions with no real twin and no MOCK_ONLY entry");
  const stale = Object.keys(MOCK_ONLY).filter((k) => real.has(k) || !fns.includes(k));
  assert.deepEqual(stale, [], "MOCK_ONLY entries that are now real, or are not mock functions");
});
