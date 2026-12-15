// The dirty-form rule: a refetch never overwrites an edit the person hasn't saved.
import assert from "node:assert/strict";
import { test } from "node:test";
import { nextDraft } from "./draftRule.ts";

test("a clean form takes the server value", () => {
  assert.equal(nextDraft({ name: "a" }, { name: "a" }, { name: "b" })?.name, "b");
});

test("an unsaved edit is kept when the server value changes", () => {
  assert.equal(nextDraft({ name: "a" }, { name: "typed" }, { name: "b" })?.name, "typed");
});

test("the first load takes the server value", () => {
  assert.equal(nextDraft(undefined, undefined, { name: "b" })?.name, "b");
  assert.equal(nextDraft(undefined, { name: "typed" }, { name: "b" })?.name, "b");
});

test("a draft that matches the old server value counts as clean", () => {
  assert.equal(nextDraft({ n: 1 }, { n: 1 }, { n: 2 })?.n, 2);
});
