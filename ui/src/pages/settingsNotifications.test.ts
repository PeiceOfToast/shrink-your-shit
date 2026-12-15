// Settings > Notifications edges (review-984): a save that partly fails reads the document again, a field refusal shows
// once (under its field), and a failed events call shows its own retry. The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getNotifications, patchTarget } from "../api/mockSettings.ts";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("a refused save reads the document again only when some save went through, so a refusal keeps what was typed", () => {
  const page = src("./settings/Notifications.tsx");
  assert.match(page, /Promise\.allSettled\(jobs\)/);
  assert.match(page, /if \(someSaved\) s\.reload\(\);/);
  assert.doesNotMatch(page, /setText\(r\.text\);\s*\n\s*\/\/ Some of the saves may have gone through: read the document again, the error stays shown\.\s*\n\s*s\.reload\(\);/);
});

test("a field refusal is not repeated in the save bar", () => {
  const page = src("./settings/Notifications.tsx");
  assert.match(page, /setText\(r\.text\);/);
  assert.doesNotMatch(page, /setText\(r\.text \?\? errText\(e\)\)/);
});

test("when the events call fails the page shows its own error and retry, not the title alone", () => {
  assert.match(src("./settings/Notifications.tsx"), /if \(!ev\.data\) return <><h2 className="set-title">Notifications<\/h2><LoadState s=\{ev\} \/><\/>;/);
});

test("the Settings comment says only Connections is not available yet", () => {
  assert.match(src("./settings/SettingsPage.tsx"), /Connections and Notifications have their API, so they show their pages\./);
});

// A non-field refusal stays visible after the reload, when the form is clean (review2 F2).
test("a refusal not on a field stays visible when the form is clean after a reload", () => {
  assert.match(src("./settings/Notifications.tsx"), /\{!d\.dirty && text && <p className="bad sm" role="alert">\{text\}<\/p>\}/);
});

// Undo clears the refusal it answers, as well as the edits (review2 #984).
test("Undo clears the refusal along with the edits", () => {
  assert.match(src("./settings/Notifications.tsx"), /onUndo=\{\(\) => \{\s*\n\s*d\.undo\(\);\s*\n\s*\/\/ Undo puts the server's copy back, so the refusal it answered goes too\.\s*\n\s*setText\(null\);\s*\n\s*setProblem\(null\);/);
});

// A target can be renamed on its card (the server takes name in PATCH /notifications/targets/{id}; QA #984).
test("each target card has an editable name, so two webhooks can be told apart", () => {
  assert.match(src("./settings/Notifications.tsx"), /<input id=\{`n-name-\$\{t\.id\}`\} className="inp" value=\{t\.name\} onChange=\{\(e\) => onChange\(\{ \.\.\.t, name: e\.target\.value \}\)\} \/>/);
});

test("a renamed target keeps its new name when the page reads it again", async () => {
  const first = (await getNotifications()).targets[0];
  assert.ok(first, "the mock has a target to rename");
  const renamed = await patchTarget(first.id, { name: "Hall speaker" });
  assert.equal(renamed.name, "Hall speaker");
  assert.equal((await getNotifications()).targets.find((t) => t.id === first.id)?.name, "Hall speaker");
});


// A blank target name is refused on the page: the server would keep the old name and answer saved (QA #987).
test("a blank target name is refused on the page before anything is sent", () => {
  assert.match(src("./settings/Notifications.tsx"), /if \(draft\.targets\.some\(\(t\) => t\.name\.trim\(\) === ""\)\) \{\s*\n\s*setText\("Each target needs a name\. Type one, then save\."\);\s*\n\s*return;/);
});

// Save sends the summary only when it changed (review M1/M4: forcing it true or false must fail here).
test("Save sends the summary only when it changed", () => {
  const page = src("./settings/Notifications.tsx");
  assert.match(page, /const summaryChanged = JSON\.stringify\(draft\.summary\) !== JSON\.stringify\(server\.summary\);/);
  assert.match(page, /\.\.\.\(summaryChanged \? \{ summary: draft\.summary \} : \{\}\)/);
});

// The summary control is on for the real build too (workshop #985 sender merged): the page does not hide it by build.
test("the summary control is shown on the real build, with its time", () => {
  const page = src("./settings/Notifications.tsx");
  assert.doesNotMatch(page, /isReal\(/);
  assert.match(page, /<Row id="n-at" label="Summary time"/);
});

// The weekly summary says it goes on Mondays, and the mock lists the same five events as the server (workshop #985).
test("the weekly summary says Mondays, and the mock lists the batch summary event", () => {
  assert.match(src("./settings/Notifications.tsx"), /\{ value: "weekly", label: "Weekly \(Mondays\)" \}/);
  assert.match(src("../api/mockSettings.ts"), /\{ code: "batch\.done", name: "A summary of finished jobs" \}/);
});
