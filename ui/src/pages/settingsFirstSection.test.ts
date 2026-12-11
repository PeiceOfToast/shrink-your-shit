import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// Settings at desktop opened on "Choose a section." with nothing selected. It now opens on the first section. The phone layout is
// unchanged: its CSS hides the body until a section is open, so the list is still the first screen there.
const page = () => readFileSync(new URL("./settings/SettingsPage.tsx", import.meta.url), "utf8");
const css = () => readFileSync(new URL("../styles/app.css", import.meta.url), "utf8");

test("with no section in the URL, Settings shows the first section, not an empty state", () => {
  const src = page();
  assert.match(src, /const shown = section \?\? SECTIONS\[0\]\.key;/);
  assert.match(src, /<Body key=\{section \?\? ""\} section=\{shown\} onDoctor=\{setFreshDoc\} \/>/);
  assert.doesNotMatch(src, /Choose a section\./);
  assert.equal(SECTIONS_FIRST(src), "general");
});

test("the list's current link follows what is shown, and the back link stays for an opened section", () => {
  const src = page();
  assert.match(src, /aria-current=\{s\.key === shown \? "page" : undefined\}/);
  assert.match(src, /\{section && <Link to="\/settings" className="set-back">← Settings<\/Link>\}/);
  assert.match(src, /<div className=\{`pagehead\$\{section \? " pagehead-desk" : ""\}`\}>/);
  assert.match(src, /<div className=\{`set\$\{section \? " open" : ""\}`\}>/);
});

test("the phone CSS still hides the body until a section opens, so the list stays first on a phone", () => {
  assert.match(css(), /\.set:not\(\.open\) \.set-main\{display:none\}/);
});

function SECTIONS_FIRST(src: string): string {
  const m = src.match(/const SECTIONS: \{ key: SettingsSection; label: string \}\[\] = \[\s*\{ key: "([a-z]+)"/);
  assert.ok(m, "SECTIONS starts with a keyed entry");
  return m[1];
}

// /settings shows General without a section in the URL; /settings/general must be a fresh form, or "Leave" on the
// leave question keeps the edits on screen with the guard off (review-1123-437d0bd).
test("the section body is keyed by the URL's section", () => {
  assert.match(page(), /<Body key=\{section \?\? ""\} section=\{shown\}/);
});
