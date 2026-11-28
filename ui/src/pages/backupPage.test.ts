// Settings > Backup on the real build: the restore's kept list is shown as the server sends it, the page has no sample
// banner, and the reasons are words (manual is never pruned). The page can't render in a node test: source pins.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = (f: string) => readFileSync(new URL(f, import.meta.url), "utf8");

test("after a restore the page says what was kept and not in the backup, by the server's names", () => {
  const page = src("./settings/Backup.tsx");
  assert.match(page, /Kept, not in this backup: /);
  assert.match(page, /restored\.keptNotInBackup\.map\(\(k\) => `\$\{k\.type === "library" \? "Library" : "Workflow"\} \$\{k\.name\}`\)/);
});

test("the Backup section has no sample banner", () => {
  assert.match(src("./settings/SettingsPage.tsx"), /case "backup": return <Backup \/>;/);
});

test("every backup reason has its words, and manual is one of them", () => {
  const page = src("./settings/Backup.tsx");
  for (const [r, words] of [["manual", "Made by hand"], ["before_update", "Before an update"], ["before_migration", "Before a migration"], ["before_import", "Before an import"], ["before_restore", "Before a restore"]]) {
    assert.match(page, new RegExp(`${r}: "${words}"`));
  }
});

// The kept line's own condition, pinned exactly: removing it leaves the line unseen (review-967 M1).
test("the kept line is shown only when the restore kept something", () => {
  assert.match(src("./settings/Backup.tsx"), /\{restored && restored\.keptNotInBackup\.length > 0 && \(/);
});

// The file picker clears its value after a pick, so the same file can be picked again after a refusal (review-967 gap 6).
test("the file picker clears its value after a pick, so the same file can be picked again", () => {
  assert.match(src("./settings/Backup.tsx"), /const f = e\.target\.files\?\.\[0\]; e\.target\.value = ""; pickFile\(f\);/);
});

// A downloaded backup is the server's file (<id>.db), and the picker takes that file back (it was .zip and .json).
test("the download is named as the server names it, and the picker takes a .db backup back", () => {
  const page = src("./settings/Backup.tsx");
  assert.match(page, /onClick=\{\(\) => download\(b\.id, `\$\{b\.id\}\.db`\)\}/);
  assert.match(page, /accept=".db"/);
});


// A restore refused on the server closes the dialog (so the sentence is readable), and a new restore clears the last one.
test("a refused restore closes the dialog, and a new restore clears the last 'Restored' line", () => {
  const page = src("./settings/Backup.tsx");
  assert.match(page, /const apply = \(\) => \{\s*\n\s*if \(!preview\) return;\s*\n\s*setRestored\(null\);/);
  assert.match(page, /\(e: unknown\) => \{\s*\n\s*setPreview\(null\);\s*\n\s*throw e;/);
});

// A new pick clears the last restore line, so a refused pick does not leave "Restored." up (qa2-967 finding 2).
test("a new pick clears the last restore line, from a kept backup or a file", () => {
  const page = src("./settings/Backup.tsx");
  assert.match(page, /const pickBackup = \(id: string\) => \{\s*\n\s*setRestored\(null\);/);
  assert.match(page, /const pickFile = \(f: File \| undefined\) => \{\s*\n\s*if \(!f\) return;\s*\n\s*setRestored\(null\);/);
});
