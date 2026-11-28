// The guided page (06) against the audit (audit-06-guided.md): the picker's Blank card, a starter's name and line on the new
// workflow, and "Try on one file" in the head. The pages can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("the picker offers a Blank card after the starters: the editor with defaults, no starter", () => {
  const page = src("./NewWorkflow.tsx");
  assert.match(page, /const BLANK: Starter = \{ id: "blank", kind: "video", name: "Blank"/);
  assert.match(page, /if \(s\.id === "blank"\) return navigate\("\/workflows\/new\/editor"\);/);
  assert.match(page, /starters\.data \? \[\.\.\.starters\.data\.filter\(\(s\) => s\.kind === "video"\), BLANK\] : \[\]/);
});

test("a new workflow from a starter takes the starter's name and line, and the default name is only for a blank one", () => {
  const page = src("./Guided.tsx");
  assert.match(page, /name: row\?\.name \?\? st\?\.name \?\? "New workflow", description: row\?\.description \?\? st\?\.line \?\? "" \}/);
  assert.match(page, /api\.createDraft\(\{ name: initial\.name, description: initial\.description, answers \}\)/);
});

test("'Try on one file' is in the head, and it moves to the file field", () => {
  const page = src("./Guided.tsx");
  assert.match(page, /<button type="button" className="btn" onClick=\{\(\) => \{ tryInput\.current\?\.scrollIntoView/);
  assert.match(page, />Try on one file<\/button>/);
  assert.match(page, /<input ref=\{tryInput\} className="inp" aria-label="File to try"/);
});

// Save as a draft keeps the starter's line as the description, as the list row shows it (audit 06, item 6).
test("save as a draft creates the new workflow with the starter's description", () => {
  const page = src("./Guided.tsx");
  const at = page.indexOf("const saveDraft = async");
  assert.ok(at > 0, "saveDraft is in Guided.tsx");
  assert.match(page.slice(at, at + 400), /api\.createDraft\(\{ name: initial\.name, description: initial\.description, answers \}\)/);
});

// Save and use it publishes the page's name and line: the preview's flow carries neither (review2-969).
test("publishing keeps the page's name and line, not the preview's empty ones", () => {
  const page = src("./Guided.tsx");
  assert.match(page, /flow: \{ \.\.\.fresh\.flow, name: initial\.name, description: initial\.description \}/);
});

// Try on one file focuses its field, so the head's button leads there (review2-969 M2).
test("the head's Try button focuses the file field", () => {
  assert.match(src("./Guided.tsx"), /tryInput\.current\?\.focus\(\);/);
});


// Blank is listed only after the starters load, so it is never the first card while they are on their way (e2e 329bd7d0).
test("the Blank card is added only once the starters have loaded", () => {
  assert.match(src("./NewWorkflow.tsx"), /const videos = starters\.data \? \[\.\.\.starters\.data\.filter\(\(s\) => s\.kind === "video"\), BLANK\] : \[\];/);
});
