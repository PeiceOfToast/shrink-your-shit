// Reconnecting a share is by the share's id, not the library's (POST /shares/{id}/reconnect), in the mock and in the panel.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { HOME_VIDEOS_SHARE } from "./fixtures/libraries.ts";
import { checkFolder, createShare, deleteShare, getShares, reconnectShare, testShare } from "./mockLibraries.ts";
import { runAction } from "./mock.ts";
import { ApiError } from "./errors.ts";

test("the mock reconnects a share by its share id and answers the Share", async () => {
  const share = await reconnectShare(HOME_VIDEOS_SHARE);
  assert.equal(share.id, HOME_VIDEOS_SHARE);
  assert.equal(share.connected, true);
});

test("the mock refuses a library id where a share id is meant", async () => {
  await assert.rejects(reconnectShare("home-videos"), (e: unknown) => e instanceof ApiError && e.code === "share_not_found");
});

test("the library panel reconnects with the library's share id, then reloads", () => {
  const src = readFileSync(new URL("../pages/LibraryPanel.tsx", import.meta.url), "utf8");
  assert.match(src, /await api\.reconnectShare\(L\.shareId\);/);
  assert.doesNotMatch(src, /api\.reconnectShare\(id\)/);
});

test("the mock's share route (runAction) reconnects by the share id, and refuses a library id", async () => {
  await assert.doesNotReject(runAction("POST", `/api/v2/shares/${HOME_VIDEOS_SHARE}/reconnect`));
  await assert.rejects(runAction("POST", "/api/v2/shares/home-videos/reconnect"), (e: unknown) => e instanceof ApiError && e.code === "share_not_found");
});


// The server's sign-in rules (CheckSignIn): an SMB share needs a password unless it is Guest; a user name is optional.
test("an SMB share needs a password unless it is Guest, and a user name is optional (as the server does)", async () => {
  await assert.rejects(testShare({ address: "//nas/media" }), (e: unknown) =>
    e instanceof ApiError && e.code === "missing_password" && e.field === "password" && e.message === "Type the share's password, or tick Guest.");
  assert.deepEqual(await testShare({ address: "//nas/media", password: "x" }), { ok: true });
  assert.deepEqual(await testShare({ address: "//nas/media", guest: true }), { ok: true });
});

// NFS takes no user name, password or Guest; the server reads the type from the address (nas:/export).
test("an NFS export takes no user name, password or Guest, and is found from its address (as the server does)", async () => {
  assert.deepEqual(await testShare({ address: "nas:/export" }), { ok: true });
  await assert.rejects(testShare({ address: "nas:/export", password: "x" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "password" && e.message === "An NFS share takes no username or password.");
  await assert.rejects(testShare({ address: "nas:/export", guest: true }), (e: unknown) => e instanceof ApiError && e.code === "invalid_request");
});

test("a guest share takes no password and no user name (as the server does)", async () => {
  await assert.rejects(testShare({ address: "//nas/media", guest: true, password: "x" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.message === "A guest share takes no password.");
  await assert.rejects(testShare({ address: "//nas/media", guest: true, username: "u" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.message === "A guest share takes no username.");
});

test("the share list is the saved shares, and a share saved with Add is in it", async () => {
  const before = await getShares();
  assert.equal(before.mode, "helper");
  assert.ok(before.items.some((s) => s.id === HOME_VIDEOS_SHARE));
  const made = await createShare({ address: "//nas/extra", username: "u", password: "p" });
  assert.ok((await getShares()).items.some((s) => s.id === made.id));
});

test("a share a library uses is not removed: the refusal is the server's sentence, and the share stays", async () => {
  await assert.rejects(deleteShare(HOME_VIDEOS_SHARE), (e: unknown) =>
    e instanceof ApiError && e.code === "share_in_use" && e.message === "A library uses this share. Remove the library first.");
  assert.ok((await getShares()).items.some((s) => s.id === HOME_VIDEOS_SHARE));
});

test("a saved share no library uses is removed, and an unknown one is not found", async () => {
  const made = await createShare({ address: "//nas/spare", username: "u", password: "p" });
  await deleteShare(made.id);
  assert.ok(!(await getShares()).items.some((s) => s.id === made.id));
  await assert.rejects(deleteShare("nope"), (e: unknown) => e instanceof ApiError && e.code === "not_found");
});

test("the Settings page has a Network shares section that lists the shares", () => {
  const page = readFileSync(new URL("../pages/settings/SettingsPage.tsx", import.meta.url), "utf8");
  assert.match(page, /\{ key: "shares", label: "Network shares" \}/);
  assert.match(page, /case "shares": return <Shares \/>;/);
  const shares = readFileSync(new URL("../pages/settings/Shares.tsx", import.meta.url), "utf8");
  assert.match(shares, /api\.getShares\(\)/);
  assert.match(shares, /api\.deleteShare\(s\.id\)/);
  assert.match(shares, />Try again<\/button>/);
  assert.match(shares, />Remove<\/button>/);
});

test("the folder check takes a path: a share id is refused, as the server's check does today", async () => {
  await assert.rejects(checkFolder({ shareId: "1" }), (e: unknown) => e instanceof ApiError && e.code === "path_required");
});
