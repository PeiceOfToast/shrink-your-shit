// New workflow opens straight into the editor (brief workflow-editor-only): the guided page is gone, and every option it
// had lives in the editor. The pages can't render in a node test: source pins, plus the address rule as plain code.
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { guidedTarget } from "../urlBar.ts";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");
const editor = src("./FlowEditor.tsx");
const picker = src("./NewWorkflow.tsx");

test("the editor's Save step says the guided page's always-on rule: never make anything worse", () => {
  assert.match(editor, /<p className="hint" style=\{\{ margin: "0 0 8px" \}\}>Always on: never make anything worse\.<\/p>/);
});

test("the guided page's file is gone", () => {
  assert.equal(existsSync(new URL("./Guided.tsx", import.meta.url)), false, "Guided.tsx is deleted");
});

test("Start always opens the editor: with its starter, or with no starter for Blank", () => {
  assert.match(picker, /if \(s\.id === "blank"\) return navigate\("\/workflows\/new\/editor"\);/);
  assert.match(picker, /navigate\(`\/workflows\/new\/editor\?starter=\$\{encodeURIComponent\(s\.id\)\}`\);/);
  assert.doesNotMatch(picker, /\/guided/, "the picker never names the guided page");
});

test("the picker drops the guided badge", () => {
  assert.doesNotMatch(picker, /wf-badge/);
});

test("the picker offers a Blank card after the starters: the editor with defaults, no starter", () => {
  assert.match(picker, /const BLANK: Starter = \{ id: "blank", kind: "video", name: "Blank"/);
  assert.match(picker, /starters\.data \? \[\.\.\.starters\.data\.filter\(\(s\) => s\.kind === "video"\), BLANK\] : \[\]/);
});

test("the Blank card is added only once the starters have loaded", () => {
  assert.match(picker, /const videos = starters\.data \? \[\.\.\.starters\.data\.filter\(\(s\) => s\.kind === "video"\), BLANK\] : \[\];/);
});

test("a starter's name and line go on the new workflow, for any starter (not only guided ones)", () => {
  assert.match(editor, /if \(detail && !row\) name = detail\.name;/);
  assert.match(editor, /return \{ flow: \{ \.\.\.p\.flow, name, description: detail\?\.line \?\? p\.flow\.description \}/);
  assert.doesNotMatch(editor, /detail\.guided/, "the editor no longer checks the starter's guided flag");
});

test("with no card, the Graphics card choice keeps Automatic choosable, says it uses the processor for now, and shows the server's reason", () => {
  assert.match(editor, /const gpuWhy = why\("video", "useGpu"\);/);
  assert.match(editor, /hint=\{gpuWhy \?\? "Made on the graphics card when a worker has one\."\}/);
  // QA on rebuild-8b539a3: a greyed Automatic was still the shown value, one the person couldn't pick.
  assert.doesNotMatch(editor, /off=\{gpuWhy/);
  // The label follows "If the graphics card can't do it": with Stop and tell me, no card means every file stops (review2-1137-5ef28a3).
  assert.match(editor, /label: ifGpuFails === "stop" \? "Automatic \(files stop until a worker has a card\)" : "Automatic \(the processor for now\)"/);
  assert.match(editor, /choices=\{gpuWhy \? gpuChoicesNoCard\(valueOf\(V, video, "ifGpuFails"\)\) : GPU_CHOICES\}/);
  assert.doesNotMatch(editor, /off=\{[^}]*gpuWhy/);
});

test("old guided addresses move to the editor, keeping the starter; a saved workflow's guided address moves to its page", () => {
  assert.equal(guidedTarget("/workflows/new/guided"), "/workflows/new/editor");
  assert.equal(guidedTarget("/workflows/7/guided"), "/workflows/7");
  assert.equal(guidedTarget("/workflows/7"), null);
  assert.equal(guidedTarget("/workflows/new/editor"), null);
  assert.equal(guidedTarget("/workflows/new"), null);
});

test("the app moves the address bar for an old guided address, and the router shows the editor for it", () => {
  const app = src("../app.tsx");
  assert.match(app, /const to = guidedTarget\(pathname\);\s*if \(to\) replaceUrl\(to \+ location\.search\);/);
  assert.doesNotMatch(app, /Guided/, "app.tsx no longer names the guided page");
  const router = src("../router.tsx");
  assert.match(router, /parts\[2\] === "guided"\) return \{ name: "workflowEditor", id: "new" \};/);
  assert.match(router, /parts\[2\] === "guided"\) return \{ name: "workflowEditor", id: parts\[1\] \};/);
  assert.doesNotMatch(router, /workflowGuided/);
});

// "Try on one file" focuses its file field when it opens, so the button leads straight there.
test("Try on one file focuses and scrolls to its file field when it opens", () => {
  assert.match(editor, /<input ref=\{tryInput\} className="inp" aria-label="File to try"/);
  assert.match(editor, /useEffect\(\(\) => \{\s*if \(tryOpen\) \{\s*tryInput\.current\?\.scrollIntoView\(\{ block: "nearest" \}\);\s*tryInput\.current\?\.focus\(\);\s*\}\s*\}, \[tryOpen\]\);/);
});
