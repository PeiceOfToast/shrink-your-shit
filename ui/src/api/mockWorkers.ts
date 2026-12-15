// Workers for the mock. Writes change an in-memory copy, so a session behaves like the app.
import { emitMockFrame } from "./mockEvents.ts";
import type { EncoderFamily, JoinCommand, JoinRequest, Worker, WorkerDetail, WorkerLibrary } from "./types.ts";
import { countedSlots } from "../format/encoders.ts";
import { ApiError } from "./errors.ts";
import { getForcedState, respond } from "./mockState.ts";
import { WORKERS } from "./fixtures/workers.ts";
import { SUMMARY } from "./fixtures/index.ts";
import { currentLibraries } from "./mockLibraries.ts";
import { NO_LIBRARIES_CODE, NO_LIBRARIES_MESSAGE } from "../format/noLibrary.ts";

// Two workers mid-update for the page: one waits for its job, one failed (its build is missing).
const UPDATING: Record<string, WorkerDetail["update"]> = {
  "nas-box": { state: "waiting", to: "rebuild-851cc623", error: null, at: new Date().toISOString() },
  "garage-pc": { state: "failed", to: "rebuild-851cc623", error: "This server has no build for darwin/arm64.", at: new Date().toISOString() },
};
let rows: WorkerDetail[] = WORKERS.map((w) => copy(w.id in UPDATING ? { ...w, update: UPDATING[w.id] } : w));

// The worker a join request becomes once it is allowed. Its hostname is what the request showed.
const JOINER: WorkerDetail = {
  id: "den-pc",
  // The server names a joined worker Worker-NNN; its hostname is what the join request showed (#1073).
  name: "Worker-001",
  address: "192.168.1.20",
  hostname: "den-pc",
  local: false,
  state: "idle",
  since: null,
  slots: 0,
  gpu: null,
  now: [],
  doneToday: 0,
  pausedGlobally: false,
  paused: false,
  finishing: 0,
  test: null,
  // A joined worker has no library yet, so it takes no file until one is set (the server's no_libraries).
  holdingBack: { code: NO_LIBRARIES_CODE, message: NO_LIBRARIES_MESSAGE },
  version: "rebuild-851cc623",
  serverVersion: "rebuild-851cc623",
  olderBuild: false,
  lastSeen: "2026-11-27T04:00:00Z",
  speed: null,
  busyUntil: null,
  update: null,
  hours: null,
  encoders: [],
  libraries: [],
  newLibraries: [],
};

const summary = (w: WorkerDetail): Worker => ({
  id: w.id,
  name: w.name,
  address: w.address,
  hostname: w.hostname,
  local: w.local,
  state: w.state,
  since: w.since,
  slots: w.slots,
  gpu: w.gpu,
  encoders: w.encoders.map((e) => ({ ...e })),
  now: w.now.map((n) => ({ ...n })),
  doneToday: w.doneToday,
  pausedGlobally: globalPaused,
  paused: globalPaused || w.paused,
  finishing: 0,
  test: w.test,
  holdingBack: w.holdingBack,
  version: w.version,
  serverVersion: w.serverVersion,
  olderBuild: w.olderBuild,
  lastSeen: w.lastSeen,
  speed: w.speed,
  busyUntil: w.busyUntil,
  update: w.update,
});

function copy(w: WorkerDetail): WorkerDetail {
  return { ...w, libraries: w.libraries.map((l) => ({ ...l })), newLibraries: w.newLibraries.map((l) => ({ ...l })), encoders: w.encoders.map((e) => ({ ...e })) };
}

function find(id: string): WorkerDetail {
  const w = rows.find((r) => r.id === id);
  if (!w) throw new ApiError("worker_not_found", "That worker doesn't exist.");
  return w;
}

// The all-workers switch. Off starts no new jobs; the files already running finish (finishing counts them, then 0).
// A worker keeps its own state, so when the switch goes back on each worker is as it was.
export const FINISH_MS = 8000;
let globalPaused = false;
let finishing = 0;
let finishTimer: ReturnType<typeof setTimeout> | undefined;

export function workersSwitch(): { paused: boolean; finishing: number } {
  return { paused: globalPaused, finishing };
}

// Each route answers with the workers list.
export function drainAllWorkers(): Promise<Worker[]> {
  return respond(() => {
    globalPaused = true;
    finishing = SUMMARY.converting.running;
    clearTimeout(finishTimer);
    finishTimer = setTimeout(() => {
      finishing = 0;
      // The finishing files are done, so no worker still shows a file on the Now column.
      rows.forEach((r) => {
        r.now = [];
      });
      emitMockFrame("worker.changed", { id: null });
    }, FINISH_MS);
    emitMockFrame("worker.changed", { id: null });
    return rows.map(summary);
  });
}

export function startAllWorkers(): Promise<Worker[]> {
  return respond(() => {
    globalPaused = false;
    finishing = 0;
    clearTimeout(finishTimer);
    emitMockFrame("worker.changed", { id: null });
    return rows.map(summary);
  });
}

export function workerName(id: string): string | undefined {
  return rows.find((r) => r.id === id)?.name;
}

// The workers that take a library, for the library page: this computer takes every library.
export function workersTaking(libraryId: string): { id: string; name: string }[] {
  return rows.filter((w) => w.local || w.libraries.some((l) => l.libraryId === libraryId)).map((w) => ({ id: w.id, name: w.name }));
}

// A folder on the worker must be a full path there: from the root, or a drive letter or a network share.
const isAbsolute = (p: string) => /^\//.test(p) || /^[A-Za-z]:[\\/]/.test(p) || /^\\\\/.test(p);
const HHMM = /^([01]\d|2[0-3]):[0-5]\d$/;

export function getWorkers(): Promise<Worker[]> {
  return respond(() => {
    // Only this computer is left in the empty state, the one row the page explains.
    const list = getForcedState() === "empty" ? rows.filter((w) => w.local) : rows;
    return list.map(summary);
  });
}

export function getWorker(id: string): Promise<WorkerDetail> {
  return respond(() => ({ ...copy(find(id)), pausedGlobally: globalPaused }));
}

// PATCH {encoders} is the whole list, in the new preference order. Files at once is the sum of the slots, so it is not sent.
export type WorkerPatch = Partial<Pick<WorkerDetail, "hours">> & {
  encoders?: { family: EncoderFamily; slots: number }[];
  libraries?: { libraryId: string; workerPath: string; mode: WorkerLibrary["mode"] }[];
};

// The encoder list, as the server checks it (contract): a family the worker lacks is invalid_encoder; each family the
// worker has once, else invalid_setting on encoders; slots 0..16; slots on a failing family are encoder_not_working.
function checkEncoders(w: WorkerDetail, list: { family: EncoderFamily; slots: number }[]): void {
  if (!Array.isArray(list)) throw new ApiError("invalid_setting", "Send the encoders as a list.", "encoders");
  const seen = new Set<EncoderFamily>();
  list.forEach((item, i) => {
    const enc = w.encoders.find((e) => e.family === item.family);
    if (!enc) throw new ApiError("invalid_encoder", "This worker has no such encoder.", `encoders[${i}].family`);
    if (seen.has(item.family)) throw new ApiError("invalid_setting", "List each encoder once.", "encoders");
    seen.add(item.family);
    if (!Number.isInteger(item.slots) || item.slots < 0 || item.slots > 16) {
      throw new ApiError("invalid_setting", "Files at once is 0 to 16.", `encoders[${i}].slots`);
    }
    if (item.slots > 0 && enc.status === "failing") {
      throw new ApiError("encoder_not_working", "That encoder failed its test. Test the encoders, then turn it on again.", `encoders[${i}].slots`);
    }
  });
  if (seen.size !== w.encoders.length) throw new ApiError("invalid_setting", "List each encoder this worker has, once.", "encoders");
}

export function patchWorker(id: string, patch: WorkerPatch): Promise<WorkerDetail> {
  return respond(() => {
    const w = find(id);
    // The old fields are refused: the encoders list (order and slots per family) replaces them.
    if (Object.keys(patch).some((k) => k === "slots" || k === "gpuSlots" || k === "primaryEncoder")) {
      throw new ApiError("invalid_setting", "Set the encoders in order, with their files at once (encoders).", "encoders");
    }
    if (patch.encoders) checkEncoders(w, patch.encoders);
    if (patch.hours) {
      const { from, to } = patch.hours;
      if (!HHMM.test(from) || !HHMM.test(to) || from === to) {
        throw new ApiError("invalid_setting", "Pick two different times. From later than To runs overnight.", "hours");
      }
    }
    if (patch.libraries) {
      if (w.local) throw new ApiError("local_worker", "This computer takes every library, at the same paths.");
      const known = currentLibraries();
      const next: WorkerLibrary[] = [];
      patch.libraries.forEach((l, i) => {
        const field = `libraries[${i}].workerPath`;
        if (!known.some((k) => k.id === l.libraryId)) throw new ApiError("invalid_setting", "That library doesn't exist.", `libraries[${i}].libraryId`);
        // No folder is the no-mount library: its files go by transfer, as the server stores it (workers.go).
        const workerPath = l.workerPath.trim();
        if (workerPath !== "" && !isAbsolute(workerPath)) throw new ApiError("invalid_setting", "Enter the folder's full path on that machine.", field);
        const old = w.libraries.find((o) => o.libraryId === l.libraryId);
        const keep = old !== undefined && old.workerPath === workerPath;
        next.push({
          libraryId: l.libraryId,
          name: known.find((k) => k.id === l.libraryId)!.name,
          serverPath: known.find((k) => k.id === l.libraryId)!.path,
          workerPath,
          mode: l.mode,
          test: keep ? old.test : { state: "untested" },
        });
      });
      w.libraries = next;
      // Saving the list is what makes the new libraries count as seen.
      w.newLibraries = [];
      // A remote worker with no library takes no work; one library set lifts it.
      if (!w.local) {
        if (next.length === 0) w.holdingBack = { code: NO_LIBRARIES_CODE, message: NO_LIBRARIES_MESSAGE };
        else if (w.holdingBack?.code === NO_LIBRARIES_CODE) w.holdingBack = null;
      }
    }
    if (patch.hours !== undefined) w.hours = patch.hours;
    if (patch.encoders) {
      w.encoders = patch.encoders.map((item) => ({ ...w.encoders.find((e) => e.family === item.family)!, slots: item.slots }));
      // The worker's files at once leave out the failing and untested families (the server's sum).
      w.slots = w.encoders.reduce((n, e) => n + countedSlots(e), 0);
    }
    emitMockFrame("worker.changed", { id });
    return copy(w);
  });
}

// Pause or resume one worker, as the server does: the worker's own pause sets paused and leaves its state as the queue
// has it (idle or converting). The page reads paused, not state, so a pause shows and can be undone.
function setOwnPause(id: string, paused: boolean): Promise<Worker> {
  return respond(() => {
    const w = find(id);
    if (w.state === "offline") throw new ApiError("worker_offline", "This worker is offline.");
    w.paused = paused;
    w.since = paused ? new Date().toISOString() : null;
    emitMockFrame("worker.changed", { id });
    return summary(w);
  });
}

// Pausing with finish: true lets the files it is on finish first; false stops the running one now.
export function pauseWorker(id: string, _finish: boolean): Promise<Worker> {
  return setOwnPause(id, true);
}

export function resumeWorker(id: string): Promise<Worker> {
  return setOwnPause(id, false);
}

// The line the new machine runs: it installs syp and asks to join. No code: its request waits on the server until an
// admin allows or denies it. The same line as the server's contract golden (worker-join-command.json).
export function getJoinCommand(): Promise<JoinCommand> {
  return respond(() => ({
    command: "if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- \"$1\"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL \"$1\"; }; else echo \"install: needs wget or curl; install one with: apt install wget\" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n \"$s\" ] || { echo \"install: the download was empty; try again\" >&2; false; }; } && sh -c \"$s\" sh --worker 192.168.1.10:8484",
    plainHTTP: true,
  }));
}

// Join requests start waiting with the page: two machines asked, the newest first. Each allowed one becomes its worker.
const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const ASKS: { request: JoinRequest; worker: WorkerDetail }[] = [
  {
    request: { id: "join-2", name: "Shed NAS", address: "192.168.1.24", hostname: "shed-nas", os: "linux", arch: "arm64", version: "rebuild-851cc623", encoders: ["cpu"], requestedAt: ago(3) },
    worker: { ...JOINER, id: "shed-nas", name: "Worker-002", address: "192.168.1.24", hostname: "shed-nas", encoders: [] },
  },
  {
    request: { id: "join-1", name: "Den PC", address: JOINER.address, hostname: "den-pc", os: "linux", arch: "amd64", version: "rebuild-851cc623", encoders: ["qsv", "cpu"], requestedAt: ago(9) },
    worker: JOINER,
  },
];
let pending: JoinRequest[] = ASKS.map((a) => a.request);

// Pending requests only, newest first.
export function listJoinRequests(): Promise<JoinRequest[]> {
  return respond(() => pending.map((r) => ({ ...r, encoders: [...r.encoders] })));
}

// The server's sentences for an answer (internal/api/worker_wire.go): answered, or gone.
function answerable(requestId: string): (typeof ASKS)[number] {
  const ask = ASKS.find((a) => a.request.id === requestId);
  if (!ask) throw new ApiError("join_not_found", "This join request isn't here any more.");
  if (!pending.some((r) => r.id === requestId)) throw new ApiError("join_request_answered", "That request was already answered.");
  return ask;
}

// Allow adds the worker, and takes its request off the waiting list. The other request stays.
export function allowJoinRequest(requestId: string): Promise<Worker> {
  return respond(() => {
    const ask = answerable(requestId);
    pending = pending.filter((r) => r.id !== requestId);
    if (!rows.some((r) => r.id === ask.worker.id)) rows = [...rows, copy(ask.worker)];
    emitMockFrame("pairing.changed", { id: requestId });
    emitMockFrame("worker.changed", { id: ask.worker.id });
    return summary(find(ask.worker.id));
  });
}

// Deny takes the request off the waiting list; a denied request never shows again.
export function denyJoinRequest(requestId: string): Promise<void> {
  return respond(() => {
    answerable(requestId);
    pending = pending.filter((r) => r.id !== requestId);
    emitMockFrame("pairing.changed", { id: requestId });
  });
}

// Remove takes any worker but this computer. An online worker's running job goes back in the queue.
export function removeWorker(id: string): Promise<void> {
  return respond(() => {
    // The server's sentences for Remove (internal/api/worker_pairing.go).
    const w = find(id);
    if (w.local) throw new ApiError("local_worker", "This computer can't be removed.");
    rows = rows.filter((r) => r.id !== id);
    emitMockFrame("worker.changed", { id });
  });
}

// Starts a folder test on one remote worker. The result arrives through waitForPathTest (the worker.path_test event).
export function testWorkerPath(id: string, libraryId: string): Promise<{ state: "pending" }> {
  return respond(() => {
    const w = find(id);
    if (w.state === "offline") throw new ApiError("worker_offline", "This worker is offline, so its folder can't be checked.");
    const l = w.libraries.find((x) => x.libraryId === libraryId);
    if (!l) throw new ApiError("invalid_setting", "Tick the library first.", "libraryId");
    l.test = { state: "pending" };
    return { state: "pending" as const };
  });
}

export function waitForPathTest(id: string, libraryId: string, _signal?: AbortSignal): Promise<WorkerLibrary["test"]> {
  return new Promise((resolve) => {
    setTimeout(() => {
      const l = find(id).libraries.find((x) => x.libraryId === libraryId);
      if (!l) return resolve({ state: "failed", message: "The library isn't taken any more." });
      // The mock fails a path that says "missing", so the failed state can be shown.
      l.test = l.workerPath.includes("missing")
        ? { state: "failed", at: new Date().toISOString(), message: `Folder not found on ${find(id).name}.` }
        : { state: "ok", at: new Date().toISOString() };
      resolve({ ...l.test });
    }, 1500);
  });
}

// Test the encoders (POST /api/v2/workers/{id}/capabilities/test): the server answers a run id at once, and the result
// lands on the worker a moment later. The mock's untested families pass; a failing one stays failing.
export const ENCODER_TEST_MS = 1500;
let runSeq = 0;
export function startEncoderTest(id: string): { runId: string } {
  const w = find(id);
  if (w.state === "offline") throw new ApiError("worker_offline", "That worker is offline. Bring it back, then test again.");
  const runId = `encoder-test-${++runSeq}`;
  // The worker's test state (workshop #904): this run, running until it finishes.
  const set = (test: WorkerDetail["test"]) => {
    const cur = rows.find((r) => r.id === id);
    if (cur) cur.test = test;
  };
  set({ runId, running: true, finishedAt: null });
  setTimeout(() => {
    const cur = rows.find((r) => r.id === id);
    if (cur) cur.encoders = cur.encoders.map((e) => (e.status === "untested" ? { ...e, status: "ok", reason: null } : e));
    set({ runId, running: false, finishedAt: new Date().toISOString() });
  }, ENCODER_TEST_MS);
  return { runId };
}
