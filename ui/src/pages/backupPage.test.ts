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
  for (const r of ["manual", "before_update", "before_migration", "before_import", "before_restore"]) assert.match(page, new RegExp(`${r}: "`));
});

// A downloaded backup is the server's file (<id>.db), and the picker takes that file back (it was .zip and .json).
test("the download is named as the server names it, and the picker takes a .db backup back", () => {
  const page = src("./settings/Backup.tsx");
  assert.match(page, /onClick=\{\(\) => download\(b\.id, `\$\{b\.id\}\.db`\)\}/);
  assert.match(page, /accept=".db"/);
});

