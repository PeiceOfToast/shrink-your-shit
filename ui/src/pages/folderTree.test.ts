// The folder tree in Browse: the chain opened to the start, loading each folder's children once, and a failed folder
// showing its own error only. (The "Use this folder" pick of the selected folder while another loads is the browser's
// own state; it is checked in the browser, see proof/folder-tree-browse.)
import assert from "node:assert/strict";
import { test } from "node:test";
import { query } from "../api/http.ts";
import type { FolderListing } from "../api/types.ts";
import { FolderCache, ancestorsOf } from "./folderTree.ts";

test("the tree opens along the path from the top folder to the start", () => {
  assert.deepEqual(ancestorsOf("/media/movies/4k"), ["/", "/media", "/media/movies", "/media/movies/4k"]);
  assert.deepEqual(ancestorsOf("/"), ["/"]);
  assert.deepEqual(ancestorsOf("/media/movies/"), ["/", "/media", "/media/movies"]);
});

test("opening a folder loads its children once; reopening it uses what was loaded", async () => {
  let calls = 0;
  const listing = (path: string): Promise<FolderListing> => {
    calls++;
    return Promise.resolve({ path, parent: null, folders: [{ name: "x", path: `${path}/x` }] });
  };
  let changed = 0;
  const cache = new FolderCache(listing, () => changed++);
  cache.ensure("/media");
  assert.equal(cache.get("/media")?.status, "loading");
  cache.ensure("/media"); // opened again while loading, or closed and reopened
  await new Promise((r) => setImmediate(r));
  assert.equal(calls, 1, "listed once");
  assert.equal(changed, 1, "one redraw when the listing arrives");
  cache.ensure("/media");
  assert.equal(calls, 1, "reopening does not list again");
  assert.deepEqual(cache.get("/media"), { status: "ok", folders: [{ name: "x", path: "/media/x" }] });
});

test("a folder that fails shows its own error; the others still load", async () => {
  const listing = (path: string): Promise<FolderListing> =>
    path === "/bad" ? Promise.reject(new Error("That folder isn't there.")) : Promise.resolve({ path, parent: null, folders: [] });
  const cache = new FolderCache(listing, () => {});
  cache.ensure("/bad");
  cache.ensure("/good");
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(cache.get("/bad"), { status: "error", message: "That folder isn't there." });
  assert.deepEqual(cache.get("/good"), { status: "ok", folders: [] });
});

test("a folder name with spaces and parentheses goes to the server unchanged", () => {
  const opened = "/mnt/Videos/shrink-test/Chernobyl (run 2)";
  const q = query({ path: opened });
  assert.equal(new URLSearchParams(q.replace(/^\?/, "")).get("path"), opened);
});
