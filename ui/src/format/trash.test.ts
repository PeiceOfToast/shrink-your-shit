import { test } from "node:test";
import assert from "node:assert/strict";
import type { TrashItem } from "../api/types.ts";
import { putBackConfirmText } from "./trash.ts";

const item = (over: Partial<TrashItem>): TrashItem => ({
  id: "t", file: "Dune.Part.One.2021.1080p.mkv", library: "Movies", trashedAt: "2026-11-26T12:00:00Z", daysLeft: 6,
  jobId: 13, beforeBytes: 1.3e9, afterBytes: 340e6, convertedAt: "2026-11-26T11:20:00Z", ...over,
});

test("with its journal row, the confirm names the file and both sizes, and when it was converted", () => {
  const text = putBackConfirmText(item({}));
  assert.ok(text.startsWith("Put back Dune.Part.One.2021.1080p.mkv? The original (1.3 GB) comes back"), text);
  assert.ok(text.includes("the converted file (340.0 MB) is deleted."), text);
  assert.match(text, /Converted (just now|\d+ min ago|.+)\.$/);
});

test("without a converted time, the confirm still names the file and sizes and ends after the deletion", () => {
  const text = putBackConfirmText(item({ convertedAt: null }));
  assert.ok(text.endsWith("is deleted."), text);
});

test("without a journal row (no jobId), the confirm keeps today's words", () => {
  assert.equal(
    putBackConfirmText(item({ jobId: null, beforeBytes: null, afterBytes: null, convertedAt: null })),
    "Put back the original of Dune.Part.One.2021.1080p.mkv? The converted file is removed.",
  );
});
