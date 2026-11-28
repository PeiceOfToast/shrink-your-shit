// A fresh install lists no sample workflows, as the real server makes none; a workflow the person makes shows.
import assert from "node:assert/strict";
import { test } from "node:test";
import { listWorkflows, createWorkflowRow } from "./mockWorkflows.ts";
import { setFreshInstall } from "./mockState.ts";
import { WORKFLOW_ROWS } from "./fixtures/workflowRows.ts";

test("a fresh install lists no sample workflows; a workflow the person makes shows; the samples return when the flag is off", async () => {
  setFreshInstall(true);
  assert.deepEqual(await listWorkflows(), [], "no samples on a fresh install");
  const id = createWorkflowRow({ name: "Mine", description: "", madeWith: "guided" });
  const shown = await listWorkflows();
  assert.deepEqual(shown.map((r) => r.id), [id], "the made workflow shows, and nothing else");
  setFreshInstall(false);
  assert.equal((await listWorkflows()).length, WORKFLOW_ROWS.length + 1, "the samples come back once the flag is off");
});
