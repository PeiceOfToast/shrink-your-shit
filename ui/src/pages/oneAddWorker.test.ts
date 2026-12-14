import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// The Workers page had two Add worker buttons: the page header's and one in the amber banner shown when only this computer is a worker.
// The header button stays (it is shown in every state); the banner keeps its text and loses its button.
test("the Workers page has one Add worker button, in the page header", () => {
  const src = readFileSync(new URL("./Workers.tsx", import.meta.url), "utf8");
  assert.equal((src.match(/>Add worker<\/button>/g) ?? []).length, 1, "one button label");
  assert.equal((src.match(/onClick=\{addWorker\}/g) ?? []).length, 1, "one button wired to addWorker");
  assert.match(src, /<div className="pagehead">[\s\S]*?<button type="button" className="btn primary sm" onClick=\{addWorker\}>Add worker<\/button>/);
  const banner = src.slice(src.indexOf('<div className="note">'), src.indexOf('<section className="card"'));
  assert.ok(banner.length > 0, "the banner is still there");
  assert.doesNotMatch(banner, /<button/, "the banner has no button");
  assert.match(banner, /Add a worker to convert files on another computer or a NAS as well\./);
});
