// Mock frames: a mock write sends its changed frame to the open stream, the same frames the real wire reads.
import assert from "node:assert/strict";
import { test } from "node:test";
import { emitMockFrame, openMockEvents } from "./mockEvents.ts";
import { patchSettings } from "./mockSettings.ts";

test("an emitted frame reaches an open stream; a closed stream gets nothing", () => {
  const got: string[] = [];
  const close = openMockEvents({ onFrame: (f) => got.push(f.kind), onResync: () => {} });
  emitMockFrame("worker.changed", { id: "w-1" });
  close();
  emitMockFrame("worker.changed", { id: "w-2" });
  assert.deepEqual(got, ["worker.changed"]);
});

test("a mock settings save sends settings.changed for its section", async () => {
  const got: unknown[] = [];
  const close = openMockEvents({ onFrame: (f) => got.push([f.kind, f.data]), onResync: () => {} });
  await patchSettings({ general: { serverName: "Living room" } });
  close();
  assert.deepEqual(got, [["settings.changed", { id: "general" }]]);
});
