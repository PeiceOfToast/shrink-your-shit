// The folder tree in Browse: the chain down to the start (read from the server's parent links), the rule for where
// the start's lookup may move the tree, and a folder's listing loading once, retrying after a failure.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError } from "../api/errors.ts";
import type { FolderListing } from "../api/types.ts";
import { FolderCache, ancestorChain, startPick } from "./folderTree.ts";

// A server's listings: each folder's parent is what the server reports (null at the top).
function fakeServer(tree: Record<string, { parent: string | null; folders: string[] }>) {
  return async (path: string): Promise<FolderListing> => {
    const f = tree[path];
    if (!f) throw new ApiError("not_found", "That folder isn't there.", "path");
    return { path, parent: f.parent, folders: f.folders.map((n) => ({ name: n, path: `${path}/${n}` })) };
  };
}

test("the chain runs from the top folder down to the start, using the server's parent links", async () => {
  const list = fakeServer({
    "/": { parent: null, folders: ["media"] },
    "/media": { parent: "/", folders: ["movies"] },
    "/media/movies": { parent: "/media", folders: ["4k"] },
    "/media/movies/4k": { parent: "/media/movies", folders: [] },
  });
  const f = await list("/media/movies/4k");
  assert.deepEqual(await ancestorChain(f, list), ["/", "/media", "/media/movies", "/media/movies/4k"]);
});

test("a Windows drive is the top of its chain, so D:\\Media\\Movies opens", async () => {
  const list = async (path: string): Promise<FolderListing> => {
    const parents: Record<string, string | null> = { "D:\\": null, "D:\\Media": "D:\\", "D:\\Media\\Movies": "D:\\Media" };
    if (!(path in parents)) throw new ApiError("not_found", "That folder isn't there.", "path");
    return { path, parent: parents[path], folders: [] };
  };
  const f = await list("D:\\Media\\Movies");
  assert.deepEqual(await ancestorChain(f, list), ["D:\\", "D:\\Media", "D:\\Media\\Movies"]);
});

test("a parent that can't be read ends the chain there", async () => {
  const list = async (path: string): Promise<FolderListing> => {
    if (path === "/media") throw new Error("unreachable");
    return { path, parent: "/media", folders: [] };
  };
  assert.deepEqual(await ancestorChain(await list("/media/movies"), list), ["/media/movies"]);
});

test("the start's lookup opens the tree when the person has not acted", () => {
  const r = startPick({ selected: null, acted: false }, "/media/movies", ["/", "/media", "/media/movies"]);
  assert.equal(r.selected, "/media/movies");
  assert.deepEqual(r.opened, ["/", "/media", "/media/movies"]);
});

test("a late start lookup does not move a folder the person selected (12-03 class)", () => {
  // The start folder loads after the person clicked /mnt/other: Use this folder must still pick /mnt/other.
  const r = startPick({ selected: "/mnt/other", acted: true }, "/mnt/Videos/slow", ["/", "/mnt", "/mnt/Videos", "/mnt/Videos/slow"]);
  assert.equal(r.selected, "/mnt/other");
  assert.equal(r.opened, null, "the tree the person opened is left alone");
});

test("a person who only opened folders keeps their tree, and the start still sets the selection", () => {
  const r = startPick({ selected: null, acted: true }, "/mnt/Videos", ["/", "/mnt", "/mnt/Videos"]);
  assert.equal(r.selected, "/mnt/Videos");
  assert.equal(r.opened, null);
});

test("a folder that is opened loads once; reopening shows what was loaded", async () => {
  let calls = 0;
  const cache = new FolderCache(async (path) => {
    calls++;
    return { path, parent: null, folders: [{ name: "x", path: `${path}/x` }] };
  }, () => {});
  cache.ensure("/media");
  cache.ensure("/media");
  await new Promise((r) => setImmediate(r));
  cache.ensure("/media");
  assert.equal(calls, 1);
  assert.deepEqual(cache.get("/media"), { status: "ok", folders: [{ name: "x", path: "/media/x" }] });
});

test("a folder whose listing failed is listed again when it is opened again", async () => {
  let calls = 0;
  const cache = new FolderCache(async (path) => {
    calls++;
    if (calls === 1) throw new ApiError("unreachable", "The share didn't answer.");
    return { path, parent: null, folders: [] };
  }, () => {});
  cache.ensure("/share");
  await new Promise((r) => setImmediate(r));
  assert.equal(cache.get("/share")?.status, "error");
  cache.ensure("/share");
  await new Promise((r) => setImmediate(r));
  assert.equal(calls, 2);
  assert.deepEqual(cache.get("/share"), { status: "ok", folders: [] });
});

test("a failed folder shows its own error; the others still load", async () => {
  const cache = new FolderCache(async (path) => {
    if (path === "/bad") throw new Error("That folder isn't there.");
    return { path, parent: null, folders: [] };
  }, () => {});
  cache.ensure("/bad");
  cache.ensure("/good");
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(cache.get("/bad"), { status: "error", message: "That folder isn't there." });
  assert.deepEqual(cache.get("/good"), { status: "ok", folders: [] });
});
