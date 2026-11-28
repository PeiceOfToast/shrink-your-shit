// The mock's backup refusals are the server's (backups_restore.go, backups.go): the same codes, fields and sentences.
import assert from "node:assert/strict";
import { test } from "node:test";
import { applyBackup, previewBackup } from "./mockSettings.ts";
import { ApiError } from "./errors.ts";

test("a preview with no file and no backup is refused: choose a backup file", async () => {
  await assert.rejects(previewBackup({}), (e: unknown) => e instanceof ApiError && e.code === "not_a_backup" && e.message === "Choose a backup file to upload.");
});

test("a file that is not a backup of this app is refused with the server's sentence", async () => {
  await assert.rejects(previewBackup({ file: new File(["x"], "photo.jpg") }), (e: unknown) =>
    e instanceof ApiError && e.code === "not_a_backup" && e.message === "That file is not a backup of this app.");
});

test("a kept backup that is gone is refused: backup_not_found", async () => {
  await assert.rejects(previewBackup({ backupId: "nope" }), (e: unknown) =>
    e instanceof ApiError && e.code === "backup_not_found" && e.message === "That backup doesn't exist.");
});

test("a restore from a preview that has run out is refused with the server's sentence", async () => {
  await assert.rejects(applyBackup("pv-gone"), (e: unknown) =>
    e instanceof ApiError && e.code === "preview_expired" && e.message === "That preview has expired. Preview the backup again.");
});
