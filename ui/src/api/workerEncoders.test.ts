// PATCH {encoders} on the mock, against the server's rules (contract: slices/15-rebuild/worker-encoders-api.md).
import { test } from "node:test";
import assert from "node:assert/strict";
import { getWorker, patchWorker } from "./mockWorkers.ts";
import { ApiError } from "./errors.ts";

async function refusal(p: Promise<unknown>): Promise<ApiError> {
  try {
    await p;
  } catch (e) {
    if (e instanceof ApiError) return e;
    throw e;
  }
  assert.fail("the mock should have refused the list");
}

test("a new order and slots are kept; Files at once is the sum; the list order is the preference order", async () => {
  const w = await patchWorker("office-pc", {
    encoders: [
      { family: "qsv", slots: 2 },
      { family: "cpu", slots: 0 },
      { family: "nvenc", slots: 0 },
      { family: "amf", slots: 0 },
    ],
  });
  assert.deepEqual(w.encoders.map((e) => e.family), ["qsv", "cpu", "nvenc", "amf"]);
  assert.equal(w.encoders[0].slots, 2);
  assert.equal(w.slots, 2);
  const again = await getWorker("office-pc");
  assert.deepEqual(again.encoders.map((e) => e.family), ["qsv", "cpu", "nvenc", "amf"]);
});

test("an untested family takes its slots, which are kept, but leaves them out of the files at once", async () => {
  const w = await patchWorker("office-pc", {
    encoders: [
      { family: "qsv", slots: 1 },
      { family: "cpu", slots: 0 },
      { family: "nvenc", slots: 0 },
      { family: "amf", slots: 2 },
    ],
  });
  assert.equal(w.encoders.find((e) => e.family === "amf")?.slots, 2);
  assert.equal(w.slots, 1);
});

test("a family the worker does not have is invalid_encoder on its family field", async () => {
  const e = await refusal(patchWorker("nas-box", { encoders: [{ family: "nvenc", slots: 0 }, { family: "cpu", slots: 1 }] }));
  assert.equal(e.code, "invalid_encoder");
  assert.equal(e.field, "encoders[0].family");
});

test("a missing family is invalid_setting on encoders", async () => {
  const e = await refusal(patchWorker("this-computer", { encoders: [{ family: "qsv", slots: 1 }] }));
  assert.equal(e.code, "invalid_setting");
  assert.equal(e.field, "encoders");
});

test("a duplicate family is invalid_setting on encoders", async () => {
  const e = await refusal(patchWorker("this-computer", { encoders: [{ family: "qsv", slots: 1 }, { family: "qsv", slots: 1 }] }));
  assert.equal(e.code, "invalid_setting");
  assert.equal(e.field, "encoders");
});

test("slots outside 0 to 16 are invalid_setting on that row's slots", async () => {
  const e = await refusal(patchWorker("this-computer", { encoders: [{ family: "qsv", slots: 17 }, { family: "cpu", slots: 0 }] }));
  assert.equal(e.code, "invalid_setting");
  assert.equal(e.field, "encoders[0].slots");
});

test("slots on a failing family are encoder_not_working on that row's slots", async () => {
  const e = await refusal(
    patchWorker("office-pc", {
      encoders: [
        { family: "nvenc", slots: 1 },
        { family: "qsv", slots: 1 },
        { family: "cpu", slots: 0 },
        { family: "amf", slots: 0 },
      ],
    }),
  );
  assert.equal(e.code, "encoder_not_working");
  assert.equal(e.field, "encoders[0].slots");
});

test("the old fields are refused with invalid_setting naming encoders", async () => {
  for (const patch of [{ primaryEncoder: "cpu" }, { gpuSlots: 1 }, { slots: 2 }]) {
    const e = await refusal(patchWorker("this-computer", patch as never));
    assert.equal(e.code, "invalid_setting");
    assert.equal(e.field, "encoders");
  }
});
