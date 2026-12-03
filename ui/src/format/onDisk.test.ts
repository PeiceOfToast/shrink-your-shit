import { test } from "node:test";
import assert from "node:assert/strict";
import type { OnDisk } from "../api/types.ts";
import { onDiskMatchText, onDiskSizeText, onDiskVideoText } from "./onDisk.ts";

const disk = (over: Partial<OnDisk>): OnDisk => ({
  checkedAt: "2026-12-03T05:00:00Z", path: "/media/movies/Dune.mkv", exists: true, sizeBytes: 340e6, modifiedAt: "2026-11-26T11:20:00Z",
  video: { codec: "hevc", width: 1440, height: 720 }, matches: "result", ...over,
});

test("each of the four matches reads as its words", () => {
  assert.equal(onDiskMatchText("result"), "The converted file");
  assert.equal(onDiskMatchText("original"), "The original (put back)");
  assert.equal(onDiskMatchText("changed"), "A different file than either");
  assert.equal(onDiskMatchText("missing"), "No file at this path");
});

test("the video reads as codec and size, and says so when a file has no readable video", () => {
  assert.equal(onDiskVideoText(disk({})), "HEVC 1440x720");
  assert.equal(onDiskVideoText(disk({ video: null })), "couldn't read the video");
  assert.equal(onDiskVideoText(disk({ video: null, exists: false, sizeBytes: null })), "—");
});

test("the size reads as a dash when there is no file", () => {
  assert.equal(onDiskSizeText(disk({})), "340.0 MB");
  assert.equal(onDiskSizeText(disk({ sizeBytes: null })), "—");
});
