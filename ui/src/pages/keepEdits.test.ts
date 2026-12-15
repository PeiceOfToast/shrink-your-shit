// The library panel reloaded while the person edits it (USER bug 12-03: a scan put a picked folder back).
import assert from "node:assert/strict";
import { test } from "node:test";
import { keepEdits } from "./keepEdits.ts";

const saved = { name: "Films", path: "/mnt/Videos/shrink-test", watch: "daily", paused: false, workflowId: "1" };

test("a picked, unsaved folder stays when the library reloads", () => {
  const form = { ...saved, path: "/mnt/Videos/shrink-test/Chernobyl (run 2)" };
  assert.equal(keepEdits(form, saved, { ...saved }).path, "/mnt/Videos/shrink-test/Chernobyl (run 2)");
});

test("a field the person didn't touch takes the server's new value", () => {
  const form = { ...saved, path: "/mnt/Videos/other" };
  const out = keepEdits(form, saved, { ...saved, paused: true });
  assert.deepEqual(out, { ...saved, path: "/mnt/Videos/other", paused: true });
});

test("with nothing edited, or before the first load, the server's form is used", () => {
  const server = { ...saved, name: "Movies" };
  assert.deepEqual(keepEdits({ ...saved }, saved, server), server);
  assert.deepEqual(keepEdits(null, null, server), server);
});
