import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { tabTarget } from "./useDialogFocus.ts";

test("Tab moves to the next control and wraps from the last to the first", () => {
  assert.equal(tabTarget(0, 3, false), 1);
  assert.equal(tabTarget(1, 3, false), 2);
  assert.equal(tabTarget(2, 3, false), 0);
});

test("Shift+Tab moves to the previous control and wraps from the first to the last", () => {
  assert.equal(tabTarget(2, 3, true), 1);
  assert.equal(tabTarget(0, 3, true), 2);
});

test("focus outside the dialog comes in at the first control on Tab, the last on Shift+Tab", () => {
  assert.equal(tabTarget(-1, 3, false), 0);
  assert.equal(tabTarget(-1, 3, true), 2);
});

test("a dialog with no controls gives no target", () => {
  assert.equal(tabTarget(-1, 0, false), -1);
});

// Every modal dialog in the UI calls the shared hook, and attaches its ref to the dialog element itself.
const dialogFiles: [string, number][] = [
  ["../pages/AddWorker.tsx", 1],
  ["../pages/AddLibrary.tsx", 1],
  ["../pages/JobDetail.tsx", 1],
  ["../pages/LibraryPanel.tsx", 1],
  ["../pages/NewWorkflow.tsx", 1],
  ["../pages/workerParts.tsx", 2],
  ["../pages/Workflows.tsx", 1],
  ["../pages/settings/Backup.tsx", 1],
  ["../pages/settings/SettingsPage.tsx", 1],
  ["../pages/settings/Trash.tsx", 1],
];

for (const [rel, count] of dialogFiles) {
  test(`every aria-modal dialog in ${rel} uses useDialogFocus`, () => {
    const src = readFileSync(new URL(rel, import.meta.url), "utf8");
    assert.equal(src.split('role="dialog" aria-modal="true"').length - 1, count, "dialog count");
    assert.equal(src.split('ref={dlg} role="dialog" aria-modal="true"').length - 1, count, "every dialog takes the hook's ref");
    assert.equal(src.split("useDialogFocus<").length - 1, count, "one hook call per dialog");
  });
}

// The hook focuses a dialog's first control, so a confirm that changes files must not have its action first: a second
// Enter would run it. Trash's Put back deletes the converted file (review2-1117).
test("the Trash confirm opens on Cancel, not on Put back", () => {
  const src = readFileSync(new URL("../pages/settings/Trash.tsx", import.meta.url), "utf8");
  const actions = src.slice(src.indexOf('aria-labelledby="trash-q"'));
  assert.ok(actions.indexOf(">\n              Cancel") < actions.indexOf(">\n              Put back"), "Cancel comes before Put back");
  assert.ok(actions.indexOf(">\n              Cancel") > 0);
});

// Enter on a row opens a dialog whose hook focuses its first control in the same keypress; without preventDefault the
// keypress's default action then clicks that control (Close), so the panel shut at once (qa-1117-caa7a93 F1).
for (const rel of ["../pages/Libraries.tsx", "../pages/Jobs.tsx", "../pages/Workers.tsx", "../pages/Workflows.tsx"]) {
  test(`Enter on a row in ${rel} opens without its default action`, () => {
    const src = readFileSync(new URL(rel, import.meta.url), "utf8");
    const rows = src.split('className="row-link"').slice(1).map((r) => r.slice(0, r.indexOf(">\n")));
    assert.ok(rows.length > 0, "has a row-link");
    for (const row of rows) if (row.includes('"Enter"')) assert.match(row, /e\.key === "Enter"\) \{ e\.preventDefault\(\);/);
  });
}

// Escape takes a confirm's safe action, never the file- or settings-changing one (qa-1117-caa7a93 F2), from the page like
// the other dialogs, so it works after a click takes focus off the dialog (review-1117-506a32b).
test("Escape cancels the Backup restore, Settings leave and Trash put-back confirms", () => {
  const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), "utf8");
  assert.match(read("../pages/settings/Backup.tsx"), /useKeys\(\(e\) => \{ if \(e\.key === "Escape" && preview && !busy\) setPreview\(null\); \}\);/);
  assert.match(read("../pages/settings/SettingsPage.tsx"), /useKeys\(\(e\) => \{ if \(e\.key === "Escape" && leave\) setLeave\(null\); \}\);/);
  assert.match(read("../pages/settings/Trash.tsx"), /useKeys\(\(e\) => \{ if \(e\.key === "Escape" && asking && !busy\) setAsking\(null\); \}\);/);
});
