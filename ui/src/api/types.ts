
// Response shapes for the routes in each page's "Data and API" section (Plan/pages).

// "cancelled" is a job someone stopped (POST /jobs/actions cancel); the server returns it as-is.
export type JobState = "waiting" | "running" | "done" | "failed" | "skipped" | "cancelled";

export interface Series {
  c: "ok" | "accent" | "text2" | "bad" | "trash";
  v: (number | null)[];
}

// Library row (page 09 "Data and API"). workflow is null until one is picked: status then is needs_workflow.
export type LibraryStatus = "needs_workflow" | "watching" | "scanning" | "paused" | "share_down";

export interface WorkflowRef {
  id: string;
  name: string;
}

export interface Library {
  id: string;
  name: string;
  path: string;
  shareId?: string;
  workflow: WorkflowRef | null;
  files: number;
  waiting: number;
  savedBytes: number;
  savedPct: number;
  // RFC 3339 UTC time of the last scan.
  lastScan: { at: string; found: number; new: number; changed: number } | null;
  status: LibraryStatus;
  watch: Watch;
  paused: boolean;
  // ISO time of the next scan; null while paused.
  nextScanAt: string | null;
  scanPct?: number;
  // RFC 3339 UTC time the share dropped.
  shareDownAt?: string;
}

// Watch for new files, per library. There is no "off": pause is `paused`.
export type Watch = "hourly" | "daily" | "weekly";

export interface LibraryDetail extends Library {
  watch: Watch;
  // Read-only, optional to show. Worker paths live on the Workers page.
  workers?: { id: string; name: string }[];
}

// Page 04 "Data and API": one row per workflow on the list. Only the video kind is built so far (decisions.md:57).
export type WorkflowKind = "video" | "audio" | "other" | "part";
export type WorkflowState = "published" | "draft" | "problems";

// Who uses a workflow: a library today, and a workflow once workflows can nest (page 04 "Data and API").
export interface WorkflowUse {
  type: "library" | "workflow";
  id: string;
  name: string;
}

export interface WorkflowRow {
  id: string;
  name: string;
  description: string;
  kind: WorkflowKind;
  usedBy: WorkflowUse[];
  // RFC 3339 UTC time of the last change.
  updatedAt: string;
  state: WorkflowState;
  problemCount: number;
  madeWith: "guided" | "editor";
  fitsGuided: boolean;
}

// DELETE /workflows/{id}: deleted, or refused while a library uses it (the page names them).
export type WorkflowDeleted = { ok: true } | { ok: false; code: "in_use"; usedBy: WorkflowUse[] };

export interface Preview {
  wouldConvert: number;
  total: number;
  skipped: { reason: string; count: number }[];
}

export interface FolderListing {
  path: string;
  parent: string | null;
  folders: { name: string; path: string }[];
}

export interface FolderCheck {
  videos: number;
  sizeBytes: number;
  problems: { code: string; message: string }[];
}

export interface LibraryInput {
  name: string;
  path?: string;
  shareId?: string;
  // Defaults to "daily" when omitted.
  watch?: Watch;
}

// Changed fields only.
export interface LibraryPatch {
  workflowId?: string | null;
  name?: string;
  path?: string;
  watch?: Watch;
  paused?: boolean;
}

// Shares (page 09, stage 3 item 7). The address decides the type; the form never asks.
export type ShareType = "smb" | "nfs";

// GET /shares/address?raw=: how the server reads a typed address, for the form's live "Read as …" line (no side effects).
// display is written for the person: "an SMB share" / "an NFS share". A refused address is a 400 invalid_request, field raw.
export interface ShareAddress {
  type: ShareType;
  source: string;
  sub: string;
  display: string;
}

export interface Share {
  id: string;
  name: string;
  type: ShareType;
  address: string;
  username: string;
  guest: boolean;
  hasPassword: boolean;
  connected: boolean;
  // Where the helper mounted it.
  point?: string;
  // RFC 3339 UTC time of the last connection attempt.
  since?: string;
  // Why it is not connected, in the page's words.
  reason?: string;
}

// GET /shares: the list, and how this computer mounts shares ("host" when it cannot).
export interface Shares {
  mode: "helper" | "host";
  modeReason?: string;
  items: Share[];
}

// POST /shares/test: {ok:true}, or a short code and the sentence to show.
export type ShareTest = { ok: true } | { ok: false; reason: string; message: string };

// GET /api/v2/overview, in pages/08 "Data and API" nesting. Sizes are whole bytes; times are RFC 3339 UTC.
export interface Overview {
  freed: {
    totalBytes: number;
    todayBytes: number;
    // Space that frees up when originals leave the trash, and the day it happens. Both null when the trash is empty.
    nextReleaseBytes: number | null;
    nextReleaseAt: string | null;
    // The saving still waiting in the trash now.
    inTrashBytes: number;
  };
  converted: { total: number; perDay: number };
  // null when no library is watched, so no scan is scheduled.
  waiting: { count: number; nextScanAt: string | null };
  // pct is a percent: 0.6 means 0.6 %.
  failed24h: { count: number; pct: number };
  avgShrink: { pct: number; secPerGB: number };
  series: { days: DaySeries[] };
  // The jobs converting now, in the same shape as the Jobs list.
  running: Job[];
  workersOn: boolean;
  last24h: { done: number; skipped: number; failed: number };
  libraries: Library[];
}

// One day of the charts. Freed and in-trash are bytes; the rest are job counts. null = no data that day.
export interface DaySeries {
  day: string; // local calendar day, YYYY-MM-DD
  freedBytes: number | null;
  trashBytes: number | null;
  done: number | null;
  skipped: number | null;
  failed: number | null;
}

// GET /api/v2/attention (page 08). what, means and action.label are server sentences shown as they are;
// count and latestAt are values the UI formats. action is null when the row has no button; body, when present,
// is sent as JSON as it is.
export interface Attention {
  id: string;
  level: "warn" | "error";
  what: string;
  means: string;
  count: number;
  latestAt: string;
  action: { label: string; method: string; path: string; body?: unknown } | null;
  link: string | null;
}

export interface Summary {
  converting: { running: number; workers: number };
  queue: number;
  // RFC 3339 UTC times. lastDoneAt is null until a job has finished; nextScanAt is null when no library is watched.
  lastDoneAt: string | null;
  nextScanAt: string | null;
  diskFreeBytes: number;
  failed24h: number;
  workersOffline: number;
  newErrors: number;
  // The last error line the System log was opened past (0 on a fresh install). newErrors counts errors above it.
  seenSeq: number;
  // RFC 3339 time of the line seenSeq names; null while seenSeq is 0 (and on a fresh install).
  seenAt: string | null;
  healthFailing: boolean;
  // The all-workers switch. paused is true while it is off; finishing counts the files still running then (0 otherwise).
  workers: { paused: boolean; finishing: number };
}

export interface Job {
  id: string;
  state: JobState;
  file: string;
  library: string;
  workflow: string;
  worker: string;
  // The latest step the job reached (page 02 "step"); null while waiting or when skipped.
  step: JobStepRef | null;
  // The latest progress event; null unless running.
  progress: JobProgress | null;
  // The encoder in use, plain words from the server: "NVIDIA NVENC", "Intel Quick Sync", "Intel VA-API" or "AMD VA-API"
  // (plain "VA-API" when unknown), "AMD AMF", "CPU (x265)", "CPU (x264)" or "CPU (SVT-AV1)"; null until chosen. Optional until the server's goldens carry it: a required key the goldens lack
  // fails the contract check, and an optional one passes whether or not they carry it.
  encoder?: string | null;
  // RFC 3339 UTC times; null until the step happens. Durations are whole milliseconds.
  queuedAt: string | null;
  startedAt: string | null;
  finishedAt: string | null;
  tookMs: number | null;
  result: JobResult;
  // Set when the job's swap was put back: the original is in place again and the converted file is gone. State stays
  // "done"; result keeps its sizes, which the UI shows as undone. at is RFC 3339 UTC. null otherwise.
  putBack: JobPutBack | null;
  // Converting-now card (dashboard) only.
  tileLines?: string[];
}

export interface JobPutBack {
  at: string;
}

export interface JobStepRef {
  index: number;
  count: number;
  name: string;
}

export interface JobProgress {
  // 0 to 100; the page shows a whole percent and never "0%" for a job with no real progress yet.
  pct: number;
  // The encode speed multiple (2.3 means 2.3x); null while unknown.
  speed: number | null;
  // Milliseconds left; null while unknown.
  etaMs: number | null;
  // Frames per second of the encode; null while unknown. Optional until the server sends it.
  fps?: number | null;
  // Only during a two-pass encode: which pass (1 or 2) of how many. pct and etaMs already cover both passes.
  pass?: number;
  passes?: number;
}

// The live progress frame (kind "progress", on the global stream): the running job's latest progress.
export interface ProgressFrame {
  jobId: string;
  step: JobStepRef | null;
  pct: number;
  speed: number | null;
  etaMs: number | null;
  fps?: number | null;
  encoder?: string | null;
  // Only during a two-pass encode, as on JobProgress.
  pass?: number;
  passes?: number;
}

export interface JobResult {
  // Bytes. While a job runs, sizeAfter is the estimate the saving text is built from.
  sizeBefore: number;
  sizeAfter: number | null;
  outcome: "smaller" | "bigger_kept" | "bigger_replaced" | "failed" | "skipped" | null;
  failedStep: string | null;
  reason: string | null;
  warnings: number;
  // A done job saved next to the original or in another folder: the original is still on disk, so nothing was freed.
  originalLeftInPlace?: boolean;
}

export interface JobCounts {
  all: number;
  waiting: number;
  running: number;
  failed: number;
  done: number;
  skipped: number;
}

export interface JobsPage {
  counts: JobCounts;
  items: Job[];
  next: string | null;
}

// GET /api/v2/jobs/{id}/neighbours: the ids before and after a job in the list behind the panel.
export interface JobNeighbours {
  prev: string | null;
  next: string | null;
}

// POST /api/v2/jobs/actions (S3-6a): one action ("retry" | "cancel" | "top") for a list of jobs. "done" holds
// the ids that changed; a refused id changed nothing, and its "message" is the sentence the page shows.
export interface JobActionRefusal {
  id: string;
  code: "job_not_found" | "not_retryable" | "not_movable" | "file_busy" | "not_cancellable" | "internal";
  message: string;
}

export interface JobsActionDone {
  done: string[];
  refused: JobActionRefusal[];
}

export interface JobsParams {
  state?: JobState | "all";
  library?: string; // a library id
  workflow?: string; // a workflow id
  from?: string; // YYYY-MM-DD, inclusive, on queuedAt (the server's time zone)
  to?: string; // YYYY-MM-DD, inclusive
  worker?: string; // a worker id; the jobs it ran or is running
  limit?: number;
  cursor?: string;
}

// Job details (page 03 "Data and API"). GET /jobs/{id} fills the head, Summary and Steps; the rest are their own calls.
export type StepOutcome = "done" | "nothing" | "failed" | "running" | "skipped" | "waiting";

export interface JobStep {
  index: number;
  name: string;
  outcome: StepOutcome;
  durationMs: number | null;
}

export interface LogLine {
  // RFC 3339 UTC, with milliseconds.
  time: string;
  level: "info" | "warn" | "error" | "detail";
  text: string;
}

// A setting or measurement a step used, shown as a row under the step's decision.
export interface LogValue {
  name: string;
  value: string;
  from: string;
}

export interface LogStep extends JobStep {
  decision: string;
  command: string | null;
  values: LogValue[];
  lines: LogLine[];
}

export interface MediaRow {
  group: "General" | "Video" | "Audio" | "Subtitles";
  field: string;
  // "duration" values are milliseconds and "bytes" values are whole bytes; the screen formats them.
  kind?: "text" | "duration" | "bytes";
  before: string | number;
  after: string | number | null;
  changed: boolean;
}

export interface HistoryLine {
  // RFC 3339 UTC.
  time: string;
  level: "info" | "warn" | "error";
  text: string;
}

// The Summary's "Original" line (pages/03). until is RFC 3339, set only for "trashed", otherwise null.
export interface JobOriginal {
  action: "not_yet" | "not_touched" | "trashed" | "deleted" | "restored";
  until: string | null;
}

export interface JobDetail {
  job: Job;
  path: string;
  workflow: string;
  worker: string;
  attempt: number;
  // RFC 3339 UTC; null for a job that never started.
  startedAt: string | null;
  tookMs: number | null;
  sizeBeforeBytes: number;
  sizeAfterBytes: number | null;
  finishedAt: string | null;
  writtenAt: string | null;
  // Where the new file went; null until one is written.
  outputPath: string | null;
  // Shown on the head while a job runs; milliseconds left.
  timeLeftMs: number | null;
  original: JobOriginal;
  // Same as job.putBack.
  putBack: JobPutBack | null;
  failure: { step: string; reason: string; nextAction: string; actionLabel: string } | null;
  skipReason: string | null;
  steps: JobStep[];
  // null once the detailed log has expired (7/30/90 days).
  logs: LogStep[] | null;
  media: MediaRow[];
  history: HistoryLine[];
}

// Workers (page 10 "Data and API"). GET /api/v2/workers returns Worker items; GET /api/v2/workers/{id} returns WorkerDetail.
export type WorkerState = "converting" | "idle" | "paused" | "offline";
// The graphics card's family, as the bitrate ladder names its card offsets.
export type GpuFamily = "qsv" | "nvenc" | "vaapi" | "amf";

// One file a worker is running: its job, the file's name, and the step it has reached (null before the first step starts).
export interface WorkerNow {
  jobId: string;
  file: string;
  step: JobStepRef | null;
}

export interface Worker {
  id: string;
  name: string;
  address: string; // "" for this computer
  // The machine's own hostname, as it said when it joined ("" for this computer). name is the server's Worker-NNN for a
  // worker that joined from #1073 on; the hostname tells the machines apart.
  hostname: string;
  local: boolean;
  state: WorkerState;
  since: string | null; // RFC 3339; when the state began (offline and paused show it)
  slots: number; // files at once: the sum of the encoders' slots, read-only
  gpu: { name: string; family: GpuFamily } | null;
  // One entry per encoder family the worker has, in preference order: the first is tried first.
  encoders: WorkerEncoder[];
  // Every file the worker is running, in the order they began; [] when it runs none (idle or offline).
  now: WorkerNow[];
  doneToday: number;
  // True while the all-workers switch is off. The worker's own state is kept, so it returns when the switch goes back on.
  pausedGlobally: boolean;
  // True while this worker takes no new file: its own pause, or the pause for all.
  paused: boolean;
  // Files still running while paused; 0 otherwise.
  finishing: number;
  // The latest encoder test this page asked for (POST .../capabilities/test): null before the first one. Poll until
  // runId is the one POST answered and running is false; finishedAt is then an RFC 3339 time.
  test: { runId: string; running: boolean; finishedAt: string | null } | null;
  // Why a paired worker takes no new work right now (e.g. low_disk); null when it takes work, for this computer and while
  // offline. Refreshed on each heartbeat. message is plain text.
  holdingBack: WorkerHoldingBack | null;
  // The worker's build from its last hello (this computer: the server's build); null before a paired worker's first one.
  version: string | null;
  // The server's own build.
  serverVersion: string;
  // True when version is set and is not the server's build. Builds don't order, so a newer worker is flagged too.
  olderBuild: boolean;
  // RFC 3339; a paired worker's last hello (this computer: now); null before the first one.
  lastSeen: string | null;
  // Times realtime, the median of the worker's last 5 runs; null with no history yet.
  speed: number | null;
  // RFC 3339; when the worker next frees a slot. null when a slot is free or it isn't known.
  busyUntil: string | null;
  // Updating to the server's build; null when there is nothing to do. Comes with the worker change event.
  update: WorkerUpdate | null;
}

// waiting: the build differs and it finishes its job first. updating: downloading and restarting.
// failed: it kept its old build; error says why ("This server has no build for darwin/arm64.").
export interface WorkerUpdate {
  state: "waiting" | "updating" | "failed";
  to: string; // the server's version it is moving to
  error: string | null;
  at: string; // RFC 3339
}

export interface WorkerHoldingBack {
  code: string;
  message: string;
}

// POST /workers/{id}/pause. finish true lets the running files end; false (Stop now) stops them, and their jobs go
// back to waiting.
export interface PauseWorkerBody {
  finish: boolean;
}

export interface WorkerLibrary {
  libraryId: string;
  name: string;
  serverPath: string;
  workerPath: string;
  mode: "read" | "read_write";
  test: { state: "untested" | "pending" | "ok" | "failed"; at?: string; message?: string };
}

// One encoder family the worker has (contract: slices/15-rebuild/worker-encoders-api.md).
export type EncoderFamily = "nvenc" | "qsv" | "vaapi" | "amf" | "cpu";
export interface WorkerEncoder {
  family: EncoderFamily;
  label: string; // "NVIDIA NVENC", "Intel Quick Sync", ...
  device: string | null; // the card or render node in use; null for the processor
  status: "ok" | "failing" | "untested";
  reason: string | null; // the plain sentence when failing, else null
  codecs: { name: string; ok: boolean }[]; // e.g. hevc_qsv, h264_qsv
  slots: number; // files at once on this encoder; 0 = off for scheduling
}

export interface WorkerDetail extends Worker {
  hours: { from: string; to: string } | null; // "HH:MM" in the server's local time; null = any time. from > to runs overnight.
  // Remote workers only: the libraries it takes. This computer takes every library and sends none.
  libraries: WorkerLibrary[];
  // Libraries added since this worker's list was last saved and not on it. The next PATCH {libraries} clears it.
  newLibraries: { libraryId: string; name: string }[];
}

// POST /api/v2/workers/{id}/capabilities/test: the run's id. Its results arrive as `probe` events on
// /api/v2/events, scoped to the worker, and are kept in the System log.
export interface WorkerTest {
  runId: string;
}

// A machine asking to join (GET /workers/join-requests: pending only, newest first). Allow or Deny answers it;
// a denied request never shows again. name is what the machine calls itself; the server names it Worker-NNN at Allow.
export interface JoinRequest {
  id: string;
  name: string;
  address: string;
  hostname: string;
  os: string;
  arch: string;
  version: string;
  encoders: EncoderFamily[];
  requestedAt: string; // RFC 3339
}

// GET /workers/join-command: the one line to run on the new machine; it installs syp and asks to join.
// command: wget -nv -O- <install.sh URL> | sudo sh -s -- --join <host:port> (stock containers have wget, not curl)
// curlCommand: curl -fsSL <install.sh URL> | sudo sh -s -- --join <host:port>
export interface JoinCommand {
  command: string; // wget form, shown first
  curlCommand?: string; // curl form, for those who prefer it (missing from an older server)
  plainHTTP: boolean; // the server is reached without TLS
}

// ---- Settings (page 11). Shapes are the ones in pages/11-settings.md "Data and API".

export type SettingsSection = "general" | "appearance" | "processing" | "trash" | "connections" | "shares" | "notifications" | "backup" | "health" | "access";

// First run and sign-in shapes (the server's goldens, workshop 4a59822c).
export type Setup = { needsAccount: boolean; starting: boolean };
export type SetupDone = { scanStarted: boolean };
export type Health = { ok: boolean; starting: boolean; version?: string };

// The first run's own reads: a starting workflow (page 05), the answers a workflow begins from,
// and the languages the app offers. ScanAllDone is POST /libraries/scan's answer; LibraryRemoved is
// DELETE /libraries/{id}'s, named for what it says so the two do not borrow each other's name.
export type Starter = { id: string; kind: string; name: string; line: string; icon: string; guided: boolean };
export type StarterDetail = Starter & { answers: Record<string, unknown> };
export type Language = { code: string; name: string };
export type ScanAllDone = { ok: true };
export type LibraryRemoved = { ok: true };

// Settings > Trash: an original kept after a conversion.
export interface TrashItem {
  id: string;
  file: string;
  library: string;
  trashedAt: string;
  daysLeft: number;
  // From the replace journal, for the put-back confirm; all null for an item with no journal row.
  jobId: number | null;
  // The original coming back, and the converted file that put back deletes.
  beforeBytes: number | null;
  afterBytes: number | null;
  // RFC 3339 UTC: when the job finished.
  convertedAt: string | null;
}

// GET /api/v2/jobs/{id}/on-disk: what is at the job's final path right now, re-probed on each request.
// matches compares size + modified time with the journal: result = the converted file, original = the original
// (put back), changed = something else, missing = no file. 409 not_replace for a job that didn't replace a file.
export interface OnDisk {
  checkedAt: string;
  path: string;
  exists: boolean;
  sizeBytes: number | null;
  modifiedAt: string | null;
  video: OnDiskVideo | null;
  matches: "result" | "original" | "changed" | "missing";
}

export interface OnDiskVideo {
  codec: string;
  width: number;
  height: number;
}

// One setting for the install, applied in every browser that signs in. accent null = the default green.
export interface AppearanceSettings {
  theme: "system" | "light" | "dark";
  accent: string | null;
}

export interface UpdateAvailable {
  version: string;
  notesUrl: string;
  checkedAt: string;
}

export interface GeneralSettings {
  serverName: string;
  language: "en";
  timeFormat: "24h" | "12h";
  dateFormat: "YYYY-MM-DD" | "DD.MM.YYYY" | "MM/DD/YYYY";
  checkForUpdates: boolean;
  // Read-only. The running version, and the newer release when one is found (null = up to date, never checked, or checks off).
  version: string;
  updateAvailable: UpdateAvailable | null;
  // My languages: three-letter codes, kept for the workflows that keep only some tracks.
  languages: string[];
}

export interface ProcessingSettings {
  parallelJobs: number;
  gpuJobsSeparate: boolean;
  scanSchedule: string;
  queueOrder: "newest" | "oldest" | "largest" | "smallest";
  lowPriority: boolean;
  keepOriginalsDays: number;
  lowSpaceGB: number;
  workflowsMayRunCommands: boolean;
  trashPath: string;
}

export interface LogSettings {
  jobDays: number;
  systemDays: number;
  rawDays: number;
}

export interface SettingsData {
  general: GeneralSettings;
  appearance: AppearanceSettings;
  processing: ProcessingSettings;
  logs: LogSettings;
  backupKeep: number;
}

// PATCH sends only the changed fields, nested by group.
export type SettingsPatch = {
  general?: Partial<Omit<GeneralSettings, "updateAvailable" | "version">>;
  appearance?: Partial<AppearanceSettings>;
  processing?: Partial<Omit<ProcessingSettings, "trashPath">>;
  logs?: Partial<LogSettings>;
  backupKeep?: number;
};

export type IntegrationKind = "sonarr" | "radarr" | "plex" | "jellyfin";

export interface PathMapping {
  theirPath: string;
  ourPath: string;
}

export interface LastResult {
  ok: boolean;
  message: string;
  at: string;
}

export interface Integration {
  id: string;
  kind: IntegrationKind;
  name: string;
  url: string;
  hasKey: boolean;
  pathMappings: PathMapping[];
  enabled: boolean;
  lastResult: LastResult | null;
  failingSince: string | null;
}

export interface IntegrationInput {
  kind: IntegrationKind;
  name?: string;
  url: string;
  apiKey?: string;
  pathMappings?: PathMapping[];
  enabled?: boolean;
}

export interface IntegrationTest {
  ok: boolean;
  message: string;
  version: string | null;
  folders: { theirPath: string; ourPath: string | null; inLibrary: boolean }[];
}

export type NotifyMode = "off" | "drained" | "daily" | "weekly";

// Every event listed can be sent: the app offers only the codes that fire today.
export interface NotifyEvent {
  code: string;
  name: string;
}

export interface NotifyTarget {
  id: string;
  name: string;
  kind: "webhook" | "discord";
  urlShown: string;
  enabled: boolean;
  events: string[];
  lastResult: LastResult | null;
  failingSince: string | null;
}

export interface Notifications {
  targets: NotifyTarget[];
  summary: { mode: NotifyMode; at: string };
  linkBase: string | null;
}

export interface NotifyTest {
  ok: boolean;
  message: string;
}

export interface BackupItem {
  id: string;
  name: string;
  createdAt: string;
  reason: "manual" | "before_update" | "before_migration" | "before_import" | "before_restore";
  appVersion: string;
  sizeBytes: number;
}

export interface BackupPreview {
  previewId: string;
  createdAt: string;
  appVersion: string;
  contents: BackupContents;
  warnings: string[];
}

// GET /api/v2/backups (page 11, Backup): the kept backups, newest first, and how many are kept.
export interface BackupList {
  backups: BackupItem[];
  keep: number;
}

// The set-up a backup holds, counted (page 11, Backup): what a preview shows and what a restore brought back.
export interface BackupContents {
  settings: boolean;
  workflows: number;
  libraries: number;
  shares: number;
  connections: number;
  jobs: number;
}

// A library or workflow the live set-up has and the backup does not. A restore keeps it and lists it.
export interface BackupKept {
  type: "library" | "workflow";
  id: string;
  name: string;
}

// POST /api/v2/backups/apply {previewId} (page 11, Backup): what a restore did.
export interface BackupRestored {
  restored: BackupContents;
  safetyBackup: BackupItem;
  keptNotInBackup: BackupKept[];
  warnings: string[];
}

export type CheckStatus = "ok" | "warn" | "bad" | "absent";

export interface HealthCheck {
  id: string;
  label: string;
  status: CheckStatus;
  detail: string;
  hint: string | null;
  fix: { label: string; method: "POST"; path: string } | null;
}

export interface Doctor {
  ranAt: string;
  checks: HealthCheck[];
}

// System log (page 12 "Data and API"). Items are the app-wide events of system/logging.md §3, with the kinds of §6.1.
export type LogLevel = "debug" | "info" | "warn" | "error";
export type LogKind =
  | "run_start" | "run_end" | "step_start" | "step_end" | "decision" | "command" | "probe" | "progress"
  | "size" | "move" | "warning" | "error" | "note"
  | "queued" | "picked" | "retry" | "requeued" | "cancelled" | "notified" | "original";

export interface LogEvent {
  seq: number;
  // RFC 3339 UTC, with milliseconds.
  ts: string;
  level: LogLevel;
  kind: LogKind;
  // Where it came from: Scanner, a worker by name, Web, Updates, Notifications, Health check.
  source: string;
  message: string;
  jobId: string | null;
  libraryId: string | null;
  workerId: string | null;
  // Repeats folded by the server; count is every time this line happened.
  repeat?: { count: number; firstAt: string; lastAt: string };
  // The job step the line belongs to (JobStep.index, 1-based). Job-level lines carry none.
  stepIndex?: number;
}

export interface LogCounts {
  info: number;
  warn: number;
  error: number;
}

export interface LogPage {
  // Oldest first; the newest line is last.
  items: LogEvent[];
  counts: LogCounts;
  // The cursor for the next older page (the server's nextBefore): set only when the raw page was full. A fold can make
  // a page shorter than its limit, so the length is not the test; the cursor is.
  nextBefore?: number;
}

// GET /api/v2/access/token and POST /api/v2/access/token/rotate (page 11, Access). The token is a secret: show it, never log it.
export interface AccessToken {
  token: string;
}

// GET /api/v2/log/sources: the source filter's names, in the words a person reads (page 12).
export type LogSources = string[];

// POST /api/v2/log/seen {seq} answers the seq the shell's "new errors" now counts from (page 01, page 12).
export interface LogSeen {
  seenSeq: number;
}

export interface LogParams {
  level?: "info" | "warn" | "error";
  source?: string;
  library?: string;
  worker?: string;
  // RFC 3339 UTC.
  from?: string;
  to?: string;
  q?: string;
  // Returns the lines before this seq.
  before?: number;
  limit?: number;
  // Shows debug lines.
  detail?: boolean;
  // Only lines with a seq above this.
  since?: number;
}

// The body of any refusal (4xx/5xx): http.ts turns it into an ApiError.
export type ErrorReply = { error: { code: string; message: string; field?: string } };

