// The mock's setup follows the server (#937): the password alone is a setup; a library and a starter are optional.
import assert from "node:assert/strict";
import { test } from "node:test";
import { postSetup } from "./mockSetup.ts";
import { ApiError } from "./errors.ts";

test("setup with the password only is accepted: no scan, no workflow", async () => {
  const done = await postSetup({ account: { password: "a-long-password" } });
  assert.equal(done.scanStarted, false);
});

test("setup with a known starter and no library is accepted", async () => {
  const done = await postSetup({ account: { password: "a-long-password" }, starter: { id: "shrink-videos", answers: null } });
  assert.equal(done.scanStarted, false);
});

test("setup with an unknown starter is refused", async () => {
  await assert.rejects(postSetup({ account: { password: "a-long-password" }, starter: { id: "nope", answers: null } }), (e: unknown) => e instanceof ApiError && e.field === "starter");
});
