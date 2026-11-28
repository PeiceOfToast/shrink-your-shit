// The guide's graphics-card chip follows whether a worker has a card (audit 06, item 1): greyed with the server's sentence
// on this computer, which has no card (#938), and available once a card is there.
import assert from "node:assert/strict";
import { test } from "node:test";
import { getGuide, setGraphicsCard } from "./mockFlow.ts";

const gpuChip = async () => (await getGuide()).chips.find((c) => c.id === "use_gpu")!;

test("with no graphics card the chip is greyed and says why, as the server's guide does", async () => {
  setGraphicsCard(false);
  const c = await gpuChip();
  assert.equal(c.available, false);
  assert.equal(c.why, "No worker has a graphics card.");
});

test("with a graphics card the chip is available and has no reason", async () => {
  setGraphicsCard(true);
  try {
    const c = await gpuChip();
    assert.equal(c.available, true);
    assert.equal(c.why, undefined);
  } finally {
    setGraphicsCard(false);
  }
});
