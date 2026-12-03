import { test } from "node:test";
import assert from "node:assert/strict";
import { nowColumn, phoneNowText } from "./workerNow.ts";
import type { WorkerNow } from "../api/types.ts";

const file = (n: number): WorkerNow => ({ jobId: `j${n}`, file: `f${n}.mkv`, step: null });
const files = (count: number) => Array.from({ length: count }, (_, i) => file(i + 1));

test("the Now column shows up to two files, then counts the rest", () => {
  assert.deepEqual(nowColumn([]), { shown: [], more: 0 });
  assert.deepEqual(nowColumn(files(1)), { shown: files(1), more: 0 });
  assert.deepEqual(nowColumn(files(2)), { shown: files(2), more: 0 });
  assert.deepEqual(nowColumn(files(3)), { shown: files(2), more: 1 });
});

test("the phone line names the first file and counts the others", () => {
  assert.equal(phoneNowText([]), "");
  assert.equal(phoneNowText(files(1)), " · Now: f1.mkv");
  assert.equal(phoneNowText(files(2)), " · Now: f1.mkv +1 more");
  assert.equal(phoneNowText(files(3)), " · Now: f1.mkv +2 more");
});
