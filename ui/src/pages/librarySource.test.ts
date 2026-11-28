// The network share form (page 09): a share that does not answer is a problem and saves nothing; a working one says Connected.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const src = readFileSync(new URL("./LibrarySource.tsx", import.meta.url), "utf8");
const test_ = src.slice(src.indexOf("const test = async"), src.indexOf("return (\n"));

test("the share test sends username, not user", () => {
  assert.match(test_, /username: value\.user \|\| undefined/);
  assert.doesNotMatch(test_, /\buser: value\.user/);
});

test("a share that does not answer shows its message and is not marked tested", () => {
  const refused = test_.indexOf("if (!r.ok)");
  assert.ok(refused > 0, "the form checks r.ok");
  assert.match(test_.slice(refused, test_.indexOf("onChange({ shareId: null, testRes: \"Connected\" })")), /onProblem\(\{ message: r\.message \}\);\s*return;/);
});

test("a working share says Connected with no folder count", () => {
  assert.match(test_, /testRes: "Connected"/);
  assert.doesNotMatch(test_, /folders/);
});

test("the share form has no 'can't add shares yet' note: the server mounts shares now", () => {
  assert.doesNotMatch(src, /can't be added on this build|can't add shares yet|use a folder on this server/);
  assert.doesNotMatch(src, /<div className="note" role="note"/);
});

test("the Guest checkbox: a guest share sends no user name or password, and the form hides them", () => {
  assert.match(src, /Guest \(no user name or password\)/);
  assert.match(src, /value\.guest\s*\n?\s*\? \{ address: value\.address, guest: true \}/);
  assert.match(src, /\{!value\.guest && \(/);
});

test("the Connected truth: a share the server saved but did not connect is not used by the library", () => {
  const add = readFileSync(new URL("./AddLibrary.tsx", import.meta.url), "utf8");
  assert.match(add, /if \(!created\.connected\) throw new ApiError\("share_not_connected", created\.reason/);
});

test("the signed-in fields clear the share id and the result, as the address does", () => {
  assert.match(src, /onChange=\{\(e\) => onChange\(\{ user: e\.target\.value, shareId: null, testRes: null \}\)\}/);
  assert.match(src, /onChange\(\{ password: e\.target\.value, shareId: null, testRes: null \}\)/);
});

test("a share has no Check: the folder check takes a path only", () => {
  const add = readFileSync(new URL("./AddLibrary.tsx", import.meta.url), "utf8");
  assert.match(add, /\{src\.where !== "share" && \(\s*\n\s*<button type="button" className="btn sm" onClick=\{runCheck\}/);
});

test("Test saves nothing: the share is saved once, when the library is added", () => {
  const add = readFileSync(new URL("./AddLibrary.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(src, /createShare\(/);
  assert.match(add, /const created = await api\.createShare\(auth\);/);
  assert.match(add, /setSrc\(\(s\) => \(\{ \.\.\.s, shareId: created\.id \}\)\);/);
});
