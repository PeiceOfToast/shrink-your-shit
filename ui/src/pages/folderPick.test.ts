// The folder browser while a listing loads: what is shown and picked is the folder the person opened, never the last
// listing's (USER bug 12-03: "Use this folder" reverted to /mnt/Videos on a slow share).
import assert from "node:assert/strict";
import { test } from "node:test";
import { currentListing } from "./folderPick.ts";
import { query } from "../api/http.ts";

const parent = { path: "/mnt/Videos", parent: "/mnt", folders: [{ name: "shrink-test", path: "/mnt/Videos/shrink-test" }] };
const opened = "/mnt/Videos/shrink-test/Chernobyl (run 2)";

test("while the opened folder's listing loads, the opened folder is shown and picked, not the parent", () => {
  // useApi keeps the last data while the next load runs: this is the state right after clicking into a folder.
  const r = currentListing(opened, { loading: true, data: parent });
  assert.equal(r.path, opened);
  assert.equal(r.listing, null, "the parent's folders and Up are not offered as this folder's");
});

test("once loaded, the server's listing is used", () => {
  const here = { path: opened, parent: "/mnt/Videos/shrink-test", folders: [] };
  assert.deepEqual(currentListing(opened, { loading: false, data: here }), { path: opened, listing: here });
});

test("a failed load still picks the folder that was opened", () => {
  assert.deepEqual(currentListing(opened, { loading: false }), { path: opened, listing: null });
});

test("a folder name with spaces and parentheses goes to the server unchanged", () => {
  const q = query({ path: opened });
  assert.equal(new URLSearchParams(q.replace(/^\?/, "")).get("path"), opened);
});
