// A typed folder that isn't there: Browse opens at the nearest one that is, and "Did you mean" offers only a case-only fix.
// (USER report 12-04: "/mnt/ssd/shrint-test" was typed and the path ended up at /mnt.)
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError } from "../api/errors.ts";
import type { FolderListing } from "../api/types.ts";
import { missingNote, nearestFolder, suggestFolder, type ListFolders } from "./folderFind.ts";

// A small server tree: /mnt has SSD; /mnt/SSD has shrink-test; /mnt/SSD/shrink-test has Chernobyl and Other.
const dirs: Record<string, string[]> = {
  "/": ["mnt"],
  "/mnt": ["SSD"],
  "/mnt/SSD": ["shrink-test"],
  "/mnt/SSD/shrink-test": ["Chernobyl", "Other"],
  "/mnt/SSD/shrink-test/Chernobyl": [],
  "/mnt/SSD/shrink-test/Other": [],
};

function listing(path: string): FolderListing {
  const names = dirs[path];
  if (!names) throw new ApiError("not_found", "That folder isn't there.", "path");
  const parent = path === "/" ? null : path.slice(0, path.lastIndexOf("/")) || "/";
  return { path, parent, folders: names.map((n) => ({ name: n, path: path === "/" ? `/${n}` : `${path}/${n}` })) };
}

const list: ListFolders = async (p) => listing(p);

test("a typed folder with the wrong case in a segment is suggested with the server's spelling", async () => {
  assert.equal(await suggestFolder("/mnt/ssd/shrink-test", list), "/mnt/SSD/shrink-test");
});

test("a typo with no matching folder gets no suggestion, only the error", async () => {
  assert.equal(await suggestFolder("/mnt/ssd/shrint-test", list), null);
});

test("an existing folder gets no suggestion", async () => {
  assert.equal(await suggestFolder("/mnt/SSD/shrink-test", list), null);
});

test("a segment that matches two folders ignoring case gets no suggestion", async () => {
  const twins: ListFolders = async (p) =>
    p === "/mnt" ? { path: "/mnt", parent: "/", folders: [{ name: "ssd", path: "/mnt/ssd" }, { name: "SSD", path: "/mnt/SSD" }] } : listing(p);
  assert.equal(await suggestFolder("/mnt/Ssd/x", twins), null);
});

test("the nearest existing ancestor is the folder that lists", async () => {
  const r = await nearestFolder("/mnt/ssd/shrint-test", list);
  assert.equal(r?.path, "/mnt");
});

test("a path that exists is its own nearest folder", async () => {
  const r = await nearestFolder("/mnt/SSD/shrink-test/Chernobyl/", list);
  assert.equal(r?.path, "/mnt/SSD/shrink-test/Chernobyl");
});

test("the Browse note names the typed folder and the one it shows", () => {
  assert.equal(missingNote("/mnt/ssd/shrint-test/", "/mnt"), "No folder at /mnt/ssd/shrint-test; showing /mnt");
});

// A folder that is there but whose listing fails is not evidence it is missing: no parent, no suggestion, no note.
for (const err of [
  new ApiError("invalid_request", "That folder can't be read. Choose another one.", "path"),
  new ApiError("unreachable", "The share didn't answer."),
]) {
  test(`a folder that exists but fails with ${err.code} gives no answer, not its parent`, async () => {
    let calls = 0;
    const flaky: ListFolders = async (p) => {
      calls++;
      if (p === "/mnt/SSD/shrink-test" && calls === 1) throw err;
      return listing(p);
    };
    assert.equal(await nearestFolder("/mnt/SSD/shrink-test", flaky), null);
    assert.equal(await suggestFolder("/mnt/SSD/shrink-test/x", flaky), null);
  });
}

test("Windows: a missing folder on a drive walks up to the folder that is there", async () => {
  const win: Record<string, string[]> = { "D:\\": ["Media"], "D:\\Media": ["Movies"] };
  const wlist: ListFolders = async (p) => {
    if (!(p in win)) throw new ApiError("not_found", "That folder isn't there.", "path");
    return { path: p, parent: null, folders: win[p].map((n) => ({ name: n, path: `${p.endsWith("\\") ? p : p + "\\"}${n}` })) };
  };
  assert.equal((await nearestFolder("D:\\Media\\Missing\\", wlist))?.path, "D:\\Media");
  assert.equal((await nearestFolder("D:\\Nope", wlist))?.path, "D:\\");
});

test("a path with nothing on it at all gives no answer and does not loop", async () => {
  const none: ListFolders = async () => {
    throw new ApiError("not_found", "That folder isn't there.", "path");
  };
  assert.equal(await nearestFolder("E:\\x\\y", none), null);
  assert.equal(await nearestFolder("/a/b", none), null);
});
