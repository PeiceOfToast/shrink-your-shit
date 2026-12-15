// Real client, settings group (GET/PATCH /settings): the whole document, and a PATCH of only the changed fields, nested
// by group, saved all or nothing and answered with the whole document. Refusals: invalid_setting, unknown_setting and
// read_only, each with its field.
import type * as mock from "../mock.ts";
import { request, requestBlob, requestForm, type Out } from "../http.ts";
import type { BackupItem, BackupList, BackupPreview, BackupRestored, Doctor, Integration, IntegrationTest, Notifications, NotifyEvent, NotifyTarget, NotifyTest, Worker } from "../types.ts";
import { testFinished, waitUntil } from "../../pages/encoderTest.ts";

// Connections (page 11, #986): the integrations list, add, edit, remove, and the test of one. The server's refusals
// (invalid_url, invalid_kind, missing_key, ...) reach the page as written.
export const getIntegrations: typeof mock.getIntegrations = () => request<Integration[]>("GET", "/integrations");
export const createIntegration: typeof mock.createIntegration = (input) => request<Integration>("POST", "/integrations", input);
export const patchIntegration: typeof mock.patchIntegration = (id, patch) =>
  request<Integration>("PATCH", `/integrations/${encodeURIComponent(id)}`, patch);
export const deleteIntegration: typeof mock.deleteIntegration = (id) => request<void>("DELETE", `/integrations/${encodeURIComponent(id)}`);
export const testIntegration: typeof mock.testIntegration = (input) => request<IntegrationTest>("POST", "/integrations/test", input);

// Notifications (page 11, #971): the document (the summary and the link base), its patch, the events a target can send, and a
// target's create, patch, delete and test. The server's refusals (invalid_url, invalid_request) reach the page as written.
export const getNotifications: typeof mock.getNotifications = () => request<Notifications>("GET", "/notifications");
export const patchNotifications: typeof mock.patchNotifications = (patch) => request<Notifications>("PATCH", "/notifications", patch);
export const getNotifyEvents: typeof mock.getNotifyEvents = () => request<NotifyEvent[]>("GET", "/notifications/events");
export const createTarget: typeof mock.createTarget = (input) => request<NotifyTarget>("POST", "/notifications/targets", input);
export const patchTarget: typeof mock.patchTarget = (id, patch) =>
  request<NotifyTarget>("PATCH", `/notifications/targets/${encodeURIComponent(id)}`, patch);
export const deleteTarget: typeof mock.deleteTarget = (id) => request<void>("DELETE", `/notifications/targets/${encodeURIComponent(id)}`);
export const testTarget: typeof mock.testTarget = (input) => request<NotifyTest>("POST", "/notifications/test", input);

// Backups (page 11): the kept list, make one, delete one, download its file, preview it (a kept one, or a file the
// person picked), and restore from a preview. The server's refusals reach the page as they are written.
export const getBackups: typeof mock.getBackups = () => request<BackupList>("GET", "/backups");
export const createBackup: typeof mock.createBackup = () => request<BackupItem>("POST", "/backups");
export const deleteBackup: typeof mock.deleteBackup = (id) => request<void>("DELETE", `/backups/${encodeURIComponent(id)}`);
export const downloadBackup: typeof mock.downloadBackup = (id) => requestBlob(`/backups/${encodeURIComponent(id)}/download`);
export const previewBackup: typeof mock.previewBackup = (input) => {
  if (input.file) {
    const form = new FormData();
    form.append("file", input.file);
    return requestForm<BackupPreview>("POST", "/backups/preview", form);
  }
  return request<BackupPreview>("POST", "/backups/preview", { backupId: input.backupId });
};
export const applyBackup: typeof mock.applyBackup = (previewId) => request<BackupRestored>("POST", "/backups/apply", { previewId });

export const getSettings: typeof mock.getSettings = () => request<Out<typeof mock.getSettings>>("GET", "/settings");
export const patchSettings: typeof mock.patchSettings = (patch) =>
  request<Out<typeof mock.patchSettings>>("PATCH", "/settings", patch);

// Settings > Health: the checks (GET /doctor, or /doctor?retest=1 to run them again).
export const getDoctor: typeof mock.getDoctor = (retest = false) =>
  request<Out<typeof mock.getDoctor>>("GET", "/doctor" + (retest ? "?retest=1" : ""));

// A check's fix, posted at its own path. The encoder test answers {runId}: wait for that run on the worker (the worker
// page's own check), then read the checks again. Any other answer is the doctor; any refusal is its message.
export const runHealthFix: typeof mock.runHealthFix = async (path) => {
  const reply = await request<unknown>("POST", path.replace(/^\/api\/v2/, ""));
  const runId = (reply as { runId?: unknown } | null)?.runId;
  if (typeof runId !== "string") return reply as Doctor;
  const worker = path.match(/\/workers\/([^/]+)\//)?.[1] ?? "local";
  await waitUntil(async () => testFinished(await request<Worker>("GET", `/workers/${encodeURIComponent(worker)}`), runId), {
    tries: 30,
    delayMs: 1000,
    sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
  });
  return getDoctor(true);
};
