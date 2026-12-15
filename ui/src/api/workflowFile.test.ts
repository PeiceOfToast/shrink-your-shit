// The mock's workflow export and import follow the server's contract (workflow_file.go): the same codes and sentences.
import assert from "node:assert/strict";
import { test } from "node:test";
import { exportWorkflow, importWorkflow } from "./mockWorkflows.ts";
import { ApiError } from "./errors.ts";

test("exporting a published workflow gives the file: format, version 1, the app version, and its three steps", async () => {
  const file = await exportWorkflow("shrink-videos");
  assert.equal(file.format, "syp-workflow");
  assert.equal(file.formatVersion, 1);
  assert.equal(typeof file.appVersion, "string");
  assert.equal(file.flow.steps.length, 3);
});

test("exporting a workflow nobody published is refused with the server's sentence", async () => {
  await assert.rejects(exportWorkflow("shrink-old-tv"), (e: unknown) =>
    e instanceof ApiError && e.code === "not_published" && e.message === "Publish this workflow before exporting it.");
});

test("an import of a file from the old app, or of another format version, is refused with the server's sentence", async () => {
  await assert.rejects(importWorkflow("not json"), (e: unknown) =>
    e instanceof ApiError && e.code === "not_a_workflow" && e.message === "This file is from the old app. Make the workflow again here.");
  const file = { ...(await exportWorkflow("shrink-videos")), formatVersion: 2 };
  await assert.rejects(importWorkflow(JSON.stringify(file)), (e: unknown) =>
    e instanceof ApiError && e.code === "not_a_workflow" && e.message === "This file is in format version 2. This version of syp opens format version 1.");
});

test("an import of a flow that is not the three steps is refused with the server's sentence", async () => {
  const file = await exportWorkflow("shrink-videos");
  const two = { ...file, flow: { ...file.flow, steps: file.flow.steps.slice(0, 2) } };
  await assert.rejects(importWorkflow(JSON.stringify(two)), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_flow" && e.message === "A workflow has exactly three steps: Video, Audio and Save.");
});

test("an import of a good file makes a NEW draft: a new id, and the answer carries the editor's problems", async () => {
  const file = await exportWorkflow("shrink-videos");
  const made = await importWorkflow(JSON.stringify(file));
  assert.notEqual(made.id, "shrink-videos");
  assert.ok(Array.isArray(made.problems));
});
