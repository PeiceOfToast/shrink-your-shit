// Reconnecting a share is by the share's id, not the library's (POST /shares/{id}/reconnect), in the mock and in the panel.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { HOME_VIDEOS_SHARE } from "./fixtures/libraries.ts";
import { checkFolder, createShare, deleteShare, getShares, NO_HELPER_REASON, reconnectShare, setSharesHostMode, testShare } from "./mockLibraries.ts";
import { runAction } from "./mock.ts";
import { ApiError } from "./errors.ts";

test("the mock reconnects a share by its share id and answers the Share", async () => {
  const share = await reconnectShare(HOME_VIDEOS_SHARE);
  assert.equal(share.id, HOME_VIDEOS_SHARE);
  assert.equal(share.connected, true);
});

test("the mock refuses a library id where a share id is meant", async () => {
  await assert.rejects(reconnectShare("home-videos"), (e: unknown) => e instanceof ApiError && e.code === "not_found" && e.message === "That share doesn't exist.");
});

test("the library panel reconnects with the library's share id, then reloads", () => {
  const src = readFileSync(new URL("../pages/LibraryPanel.tsx", import.meta.url), "utf8");
  assert.match(src, /await api\.reconnectShare\(L\.shareId\);/);
  assert.doesNotMatch(src, /api\.reconnectShare\(id\)/);
});

test("the mock's share route (runAction) reconnects by the share id, and refuses a library id", async () => {
  await assert.doesNotReject(runAction("POST", `/api/v2/shares/${HOME_VIDEOS_SHARE}/reconnect`));
  await assert.rejects(runAction("POST", "/api/v2/shares/home-videos/reconnect"), (e: unknown) => e instanceof ApiError && e.code === "not_found");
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
  assert.match(page, /case "shares": return <><SampleBanner group="libraries" \/><Shares \/><\/>;/);
  const shares = readFileSync(new URL("../pages/settings/Shares.tsx", import.meta.url), "utf8");
  assert.match(shares, /api\.getShares\(\)/);
  assert.match(shares, /api\.deleteShare\(s\.id\)/);
  assert.match(shares, />Try again<\/button>/);
  assert.match(shares, />Remove<\/button>/);
});

test("the folder check takes a path: a share id is refused, as the server's check does today", async () => {
  await assert.rejects(checkFolder({ shareId: "1" }), (e: unknown) => e instanceof ApiError && e.code === "path_required");
});

// A share no library uses reconnects (the saved list is what it is found in); a missing id is not_found.
test("a saved share no library uses reconnects, and a missing id is refused with the server's sentence", async () => {
  const made = await createShare({ address: "//nas/idle", username: "u", password: "p" });
  const back = await reconnectShare(made.id);
  assert.equal(back.id, made.id);
  assert.equal(back.connected, true);
  await assert.rejects(reconnectShare("nope"), (e: unknown) => e instanceof ApiError && e.code === "not_found" && e.message === "That share doesn't exist.");
});

// The server's address rules (ParseAddress): the shape, and the characters.
test("an address the server can't read is refused with its sentence on the address field", async () => {
  await assert.rejects(testShare({ address: "   " }), (e: unknown) => e instanceof ApiError && e.code === "invalid_address" && e.field === "address" && e.message === "Type the share's address.");
  await assert.rejects(testShare({ address: "hello" }), (e: unknown) => e instanceof ApiError && e.code === "invalid_address" && e.message === "A share's address looks like //server/share or server:/export.");
  await assert.rejects(testShare({ address: "//nas" }), (e: unknown) => e instanceof ApiError && e.code === "invalid_address" && e.message === "An SMB address looks like //server/share.");
  await assert.rejects(testShare({ address: "//nas/a\u0007b", guest: true }), (e: unknown) => e instanceof ApiError && e.code === "invalid_address" && e.message === "The share's address has a character that can't be used.");
});

// The server's sign-in rules beyond the ones already pinned: the user name, the domain, the password's characters.
test("a user name, a domain and a password are checked for the characters the server allows, with its fields and sentences", async () => {
  await assert.rejects(testShare({ address: "//nas/media", username: "bad\u0001user", password: "p" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "username" && e.message === "That username can't be used.");
  await assert.rejects(testShare({ address: "//nas/media", username: "HOME\\bad\u0001", password: "p" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "username");
  await assert.rejects(testShare({ address: "//nas/media", username: "u", password: "p", domain: "bad domain" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "domain" && e.message === "That domain can't be used.");
  await assert.rejects(testShare({ address: "//nas/media", username: "u", password: "two\nlines" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "password" && e.message === "That password can't be used.");
  assert.deepEqual(await testShare({ address: "//nas/media", username: "HOME\\user", password: "p" }), { ok: true }, "DOMAIN\\user is a user name, not an error");
});

// Host mode (no helper): the server's sentence once, and the rows say nothing can be tried.
test("on a computer with no share helper the list answers host mode with the server's sentence", async () => {
  setSharesHostMode(true);
  try {
    const list = await getShares();
    assert.equal(list.mode, "host");
    assert.equal(list.modeReason, NO_HELPER_REASON);
  } finally {
    setSharesHostMode(false);
  }
  assert.equal((await getShares()).mode, "helper");
});

// Each guarded line of the page goes red when it is removed: the reason under Not connected, the in-use names, host mode.
test("the page shows the reason under Not connected, names the libraries that use a share, and drops Try again in host mode", () => {
  const shares = readFileSync(new URL("../pages/settings/Shares.tsx", import.meta.url), "utf8");
  assert.match(shares, /\{!s\.connected && s\.reason && <div className="hint">\{s\.reason\}<\/div>\}/);
  assert.match(shares, /It's used by \$\{names\.join\(", "\)\}\./);
  assert.match(shares, /\{!s\.connected && !host && <button type="button" className="btn sm" onClick=\{\(\) => tryAgain\(s\)\}/);
  assert.match(shares, /list\.data\.mode === "host"\s*\n\s*\? <p className="muted sm">\{list\.data\.modeReason\}<\/p>/);
});

// QA item 4 (#960): the server's ParseAddress decides what an address is. The two forms it accepts, and the two it refuses.
test("the server accepts the nfs://server/export form and the server:export form (as ParseAddress does)", async () => {
  assert.deepEqual(await testShare({ address: "nfs://nas/export" }), { ok: true });
  assert.deepEqual(await testShare({ address: "nas:export" }), { ok: true });
});

test("an SMB server name that is not a valid host is refused with the server's sentence on the address", async () => {
  await assert.rejects(testShare({ address: "//-bad/share", password: "p" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_address" && e.field === "address" && e.message === "The server name in that address can't be used.");
});

test("a folder name that is . or .. is refused with the server's sentence on the address", async () => {
  await assert.rejects(testShare({ address: "//nas/../x", password: "p" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_address" && e.field === "address" && e.message === "The folder names in that address can't be used.");
});

// review2 F2 (#960): the other forms ParseAddress refuses for the host and the folder names, each with its sentence.
test("the host and folder-name forms ParseAddress refuses are refused with its sentences (review2 F2)", async () => {
  const host = "The server name in that address can't be used.";
  const folder = "The folder names in that address can't be used.";
  const cases: [string, string][] = [
    ["//bad host/share", host],
    ["//nas//share", folder],
    ["//nas/media/..", folder],
    ["//-nas/media", host],
    ["//[::1]/media", host],
    ["//nas/ media", folder],
  ];
  for (const [address, message] of cases) {
    await assert.rejects(testShare({ address, password: "p" }), (e: unknown) =>
      e instanceof ApiError && e.code === "invalid_address" && e.field === "address" && e.message === message, address);
  }
});

