// Libraries, workflows and folders for the mock. Writes change an in-memory copy, so a session behaves like the app.
import type { FolderCheck, FolderListing, Library, LibraryDetail, LibraryInput, LibraryPatch, Preview, Share, ShareAddress, ShareTest, Shares, Watch } from "./types.ts";
import { ApiError } from "./errors.ts";
import { getForcedState, noLibrariesYet, respond, setFreshInstall } from "./mockState.ts";
import { FOLDERS, HOME_VIDEOS_SHARE, LIBRARIES, PREVIEW } from "./fixtures/libraries.ts";
import { WORKFLOW_ROWS } from "./fixtures/workflowRows.ts";
import { nextScanFor } from "./schedule.ts";
import { workersTaking } from "./mockWorkers.ts";

let rows: Library[] = LIBRARIES.map((l) => ({ ...l }));
let seq = 0;

const norm = (p: string) => (p.length > 1 ? p.replace(/\/+$/, "") : p);
const WATCHING: Watch[] = ["hourly", "daily", "weekly"];

// The folder rules from page 09: inside another library, holding one, overlapping, or differing only in case.
function conflict(path: string, exceptId?: string): ApiError | null {
  const p = norm(path);
  for (const l of rows) {
    if (l.id === exceptId) continue;
    const q = norm(l.path);
    if (p === q) return new ApiError("overlaps", `${l.name} already watches this folder.`, "path");
    if (p.toLowerCase() === q.toLowerCase()) return new ApiError("case_twin", `${l.name} watches this folder under a different letter case.`, "path");
    if (p.startsWith(q + "/")) return new ApiError("inside_library", `This folder is inside ${l.name}, which is already a library.`, "path");
    if (q.startsWith(p + "/")) return new ApiError("holds_library", `This folder holds ${l.name}, which is already a library.`, "path");
  }
  return null;
}

function findRow(id: string): Library {
  const l = rows.find((r) => r.id === id);
  if (!l) throw new ApiError("library_not_found", "That library doesn't exist.");
  return l;
}

function checkWatching(v: unknown): asserts v is Watch {
  if (!WATCHING.includes(v as Watch)) throw new ApiError("invalid_setting", "Pick hourly, daily or weekly.", "watch");
}

// The library table and the overview read the same rows.
export function currentLibraries(): Library[] {
  return rows.map((l) => ({ ...l }));
}

export function getLibraries(): Promise<Library[]> {
  return respond(() => {
    if (noLibrariesYet()) return [];
    if (getForcedState() === "running") return rows.map((l) => (l.id === "movies" ? { ...l, status: "scanning" as const, scanPct: 62 } : { ...l }));
    return currentLibraries();
  });
}

export function getLibrary(id: string): Promise<LibraryDetail> {
  return respond(() => ({ ...findRow(id), workers: workersTaking(id) }));
}

export function createLibrary(input: LibraryInput): Promise<Library> {
  return respond(() => {
    if (!input.name.trim()) throw new ApiError("name_required", "Give the library a name.", "name");
    if (!input.path && !input.shareId) throw new ApiError("path_required", "Pick the folder with the videos.", "path");
    if (input.watch !== undefined) checkWatching(input.watch);
    if (input.path && !FOLDERS[norm(input.path)]) throw new ApiError("invalid_request", "That folder isn't on this server.", "path");
    return insertLibrary(input);
  });
}

// Adds a library to the list. The first run uses it too, with the starter's workflow when there is one.
export function insertLibrary(input: LibraryInput, workflowId?: string): Library {
  const hit = conflict(input.path ?? input.shareId ?? "");
  if (hit) throw hit;
  seq += 1;
  const id = `${input.name.toLowerCase().replace(/[^a-z0-9]+/g, "-")}-${seq}`;
  const videos = input.path ? (FOLDERS[norm(input.path)]?.videos ?? 0) : 0;
  const wf = WORKFLOW_ROWS.find((w) => w.id === workflowId);
  const lib: Library = {
    id,
    name: input.name.trim(),
    path: input.path ?? input.shareId ?? "",
    shareId: input.shareId,
    workflow: wf ? { id: wf.id, name: wf.name } : null,
    files: videos,
    waiting: wf ? videos : 0,
    savedBytes: 0,
    savedPct: 0,
    lastScan: { at: new Date().toISOString(), found: videos, new: videos, changed: 0 },
    status: wf ? "watching" : "needs_workflow",
    watch: input.watch ?? "daily",
    paused: false,
    nextScanAt: nextScanFor(input.watch ?? "daily"),
  };
  rows = [...rows, lib];
  setFreshInstall(false);
  return { ...lib };
}

// No libraries at all: a first run finished with Skip, or the switcher's Fresh install state.
export function clearLibraries(): void {
  rows = [];
}

export function patchLibrary(id: string, patch: LibraryPatch): Promise<LibraryDetail> {
  return respond(() => {
    const cur = findRow(id);
    let next: Library = { ...cur };
    if (patch.path !== undefined && norm(patch.path) !== norm(cur.path)) {
      const hit = conflict(patch.path, id);
      if (hit) throw hit;
      next.path = patch.path;
    }
    if (patch.name !== undefined) next.name = patch.name.trim() || cur.name;
    if (patch.watch !== undefined) {
      checkWatching(patch.watch);
      next.watch = patch.watch;
    }
    if (patch.workflowId !== undefined) {
      if (patch.workflowId === null) {
        next.workflow = null;
        next.status = "needs_workflow";
      } else {
        const wf = WORKFLOW_ROWS.find((w) => w.id === patch.workflowId);
        if (!wf) throw new ApiError("workflow_not_found", "That workflow doesn't exist.", "workflowId");
        next.workflow = { id: wf.id, name: wf.name };
        if (cur.status === "needs_workflow") {
          // Setting a workflow on a counted library starts queueing its files at once.
          next.status = "watching";
          next.waiting = cur.files;
        }
      }
    }
    if (patch.paused !== undefined) {
      next.paused = patch.paused;
      if (patch.paused && next.status === "watching") next.status = "paused";
      if (!patch.paused && next.status === "paused") next.status = "watching";
    }
    // nextScanAt is null while paused, and follows the chosen interval otherwise.
    next.nextScanAt = next.paused ? null : nextScanFor(next.watch);
    rows = rows.map((r) => (r.id === id ? next : r));
    return { ...next, workers: workersTaking(id) };
  });
}

export function deleteLibrary(id: string): Promise<{ ok: true }> {
  return respond(() => {
    findRow(id);
    rows = rows.filter((r) => r.id !== id);
    return { ok: true as const };
  });
}

export function scanLibrary(id: string): Promise<Library> {
  return respond(() => {
    const cur = findRow(id);
    const next: Library = cur.status === "needs_workflow" || cur.status === "share_down" ? cur : { ...cur, status: "scanning", scanPct: 0 };
    rows = rows.map((r) => (r.id === id ? next : r));
    return { ...next };
  });
}

let nextShareId = 1;

// POST /shares/{id}/reconnect: the share's library comes back to watching, and the share is answered as connected.
export function reconnectShare(shareId: string): Promise<Share> {
  return respond(() => {
    const stored = shares.find((s) => s.id === shareId);
    if (!stored) throw new ApiError("not_found", "That share doesn't exist.");
    // A library that uses the share comes back to watching too; a share no library uses just reconnects.
    const cur = currentLibraries().find((l) => l.shareId === shareId);
    if (cur) {
      const next: Library = { ...cur, status: "watching", shareDownAt: undefined };
      rows = rows.map((r) => (r.id === cur.id ? next : r));
    }
    const share: Share = { ...stored, connected: true, reason: undefined, since: new Date().toISOString() };
    shares = shares.map((s) => (s.id === shareId ? share : s));
    return share;
  });
}

// Check this folder: counts the videos and reports what Add would refuse. Saves nothing.
export function checkFolder(target: { path?: string; shareId?: string }): Promise<FolderCheck> {
  return respond(() => {
    if (!target.path && !target.shareId) throw new ApiError("path_required", "Pick the folder with the videos.", "path");
    // The server's folder check takes a path only (a share id is not accepted yet): a share is checked by its own test.
    if (target.shareId) throw new ApiError("path_required", "Pick the folder with the videos.", "path");
    const info = FOLDERS[norm(target.path!)];
    if (!info) throw new ApiError("not_found", "That folder isn't on this server.", "path");
    const hit = conflict(target.path!);
    return {
      videos: info.videos ?? 0,
      sizeBytes: info.sizeBytes ?? 0,
      problems: hit ? [{ code: hit.code, message: hit.message }] : [],
    };
  });
}

export function getFolders(path: string): Promise<FolderListing> {
  return respond(() => {
    const p = norm(path || "/media");
    const info = FOLDERS[p];
    if (!info) throw new ApiError("not_found", "That folder isn't on this server.", "path");
    return {
      path: p,
      parent: info.parent,
      folders: info.children.map((c) => ({ name: FOLDERS[c].name, path: c })),
    };
  });
}

// The server's address rules (ParseAddress, parseSMB, parseNFS, validHost and validSegment in internal/share/address.go),
// in its order. The type comes from the address: smb:// and // or \\ are SMB; nfs:// and host:path are NFS.
type ParsedAddress = { type: "smb" | "nfs"; source: string; sub: string };
function addressError(message: string): never {
  throw new ApiError("invalid_address", message, "address");
}

// The host: an IPv4 address, or DNS labels that do not start or end with a hyphen. No colon, no control character.
function validHost(h: string): boolean {
  if (!h || h.length > 253 || h[0] === "-" || h.includes(":")) return false;
  for (const ch of h) if (ch < " " || ch === "\x7f") return false;
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(h) && h.split(".").every((p) => Number(p) <= 255)) return true;
  for (const label of h.split(".")) {
    if (!label || label.length > 63 || label[0] === "-" || label[label.length - 1] === "-") return false;
    if (!/^[A-Za-z0-9-]+$/.test(label)) return false;
  }
  return true;
}

// A folder name: not empty, not . or .., no surrounding spaces, no control character, no / \ or :.
function validSegment(p: string): boolean {
  if (!p || p.length > 255 || p === "." || p === "..") return false;
  if (p.trim() !== p) return false;
  for (const ch of p) if (ch < " " || ch === "\x7f" || ch === "/" || ch === "\\" || ch === ":") return false;
  return true;
}

function parseSMB(raw: string): ParsedAddress {
  const s = raw.replace(/\\/g, "/").replace(/^\/\//, "").replace(/^\/+|\/+$/g, "");
  const parts = s.split("/");
  if (parts.length < 2) addressError("An SMB address looks like //server/share.");
  if (!validHost(parts[0])) addressError("The server name in that address can't be used.");
  for (const part of parts.slice(1)) if (!validSegment(part)) addressError("The folder names in that address can't be used.");
  return { type: "smb", source: `//${parts[0]}/${parts[1]}`, sub: parts.slice(2).join("/") };
}

// server:/export[/sub], or the nfs://server/export form. The export is the mount source; the rest is the subfolder.
function parseNFS(raw: string): ParsedAddress {
  let host: string;
  let path: string;
  const colon = raw.indexOf(":");
  const slash = raw.indexOf("/");
  if (colon >= 0) {
    host = raw.slice(0, colon);
    path = raw.slice(colon + 1);
  } else if (slash >= 0) {
    host = raw.slice(0, slash);
    path = raw.slice(slash);
  } else {
    addressError("An NFS address looks like server:/export.");
  }
  if (!validHost(host)) addressError("The server name in that address can't be used.");
  path = path.replace(/^\/+|\/+$/g, "");
  if (!path) addressError("An NFS address looks like server:/export.");
  const parts = path.split("/");
  for (const part of parts) if (!validSegment(part)) addressError("The folder names in that address can't be used.");
  return { type: "nfs", source: `${host}:/${parts[0]}`, sub: parts.slice(1).join("/") };
}

function parseAddress(raw: string): ParsedAddress {
  const s = raw.trim();
  if (!s) addressError("Type the share's address.");
  for (const ch of s) if (ch < " " || ch === "\x7f") addressError("The share's address has a character that can't be used.");
  const lower = s.toLowerCase();
  if (lower.startsWith("smb://")) return parseSMB(s.slice("smb://".length));
  if (lower.startsWith("nfs://")) return parseNFS(s.slice("nfs://".length));
  if (s.startsWith("\\\\") || s.startsWith("//")) return parseSMB(s);
  if (s.includes(":")) return parseNFS(s);
  return addressError("A share's address looks like //server/share or server:/export.");
}

// The characters the server allows (validUser, validDomain, validPassword in internal/share/service.go). Lengths are
// counted in characters here, where the server counts bytes.
function validUser(u: string): boolean {
  if (!u || u.length > 256) return false;
  for (const ch of u) if (ch < " " || ch === "\x7f") return false;
  return true;
}
function validDomain(d: string): boolean {
  if (!d || d.length > 63) return false;
  for (const ch of d) if (ch < " " || ch === "\x7f" || "/\\ ".includes(ch)) return false;
  return true;
}
function validPassword(p: string): boolean {
  if (p.length > 4096) return false;
  for (const ch of p) if (ch < " " || ch === "\x7f") return false;
  return true;
}

// The server's sign-in rules (CheckSignIn in internal/share/service.go), in its order. An NFS export takes no user name,
// domain, password or Guest. A user name may say DOMAIN\user; both parts are checked. A Guest share takes no password and
// no user name. An SMB share needs a password, and a password may not hold a control character.
function checkSignIn(address: string, input: { username?: string; password?: string; guest?: boolean; domain?: string }): void {
  const username = input.username?.trim() ?? "";
  const domain = input.domain?.trim() ?? "";
  const fail = (code: string, message: string, field: string): never => {
    throw new ApiError(code, message, field);
  };
  if (parseAddress(address).type === "nfs") {
    if (input.password || username || domain || input.guest) fail("invalid_request", "An NFS share takes no username or password.", "password");
    return;
  }
  if (username) {
    const i = username.indexOf("\\");
    const bad = !validUser(username) || (i >= 0 && (!validDomain(username.slice(0, i)) || !validUser(username.slice(i + 1))));
    if (bad) fail("invalid_request", "That username can't be used.", "username");
  }
  if (domain && !validDomain(domain)) fail("invalid_request", "That domain can't be used.", "domain");
  if (input.guest) {
    if (input.password) fail("invalid_request", "A guest share takes no password.", "password");
    if (username) fail("invalid_request", "A guest share takes no username.", "username");
    return;
  }
  if (!input.password) fail("missing_password", "Type the share's password, or tick Guest.", "password");
  if (!validPassword(input.password ?? "")) fail("invalid_request", "That password can't be used.", "password");
}

// The saved shares (GET /shares). The seeded one is the share the Home videos library uses; it is not connected.
let shares: Share[] = [
  {
    id: HOME_VIDEOS_SHARE,
    name: "Home videos",
    type: "smb",
    address: "//nas/home-videos",
    username: "viewer",
    guest: false,
    hasPassword: true,
    connected: false,
    reason: "The share did not answer.",
    since: new Date(Date.now() - 40 * 60_000).toISOString(),
  },
];

// The server's sentence for a computer with no share helper (NoHelperReason in internal/share/service.go).
export const NO_HELPER_REASON = "This computer has no share helper, so syp can't mount shares here. Mount the share on this computer and add its folder instead.";
let hostMode = false;
// Answers GET /shares as host mode, as a computer with no helper does. The page's host view is tested through this.
export function setSharesHostMode(on: boolean): void {
  hostMode = on;
}

// GET /api/v2/shares: the saved shares, in the helper's mode (or host, when this computer has no helper).
export function getShares(): Promise<Shares> {
  return respond(() => (hostMode ? { mode: "host" as const, modeReason: NO_HELPER_REASON, items: shares } : { mode: "helper" as const, items: shares }));
}

// DELETE /api/v2/shares/{id}: removes the saved share, never the files on it. A library that uses it blocks the removal.
export function deleteShare(id: string): Promise<void> {
  return respond(() => {
    if (!shares.some((s) => s.id === id)) throw new ApiError("not_found", "That share doesn't exist.");
    if (currentLibraries().some((l) => l.shareId === id)) throw new ApiError("share_in_use", "A library uses this share. Remove the library first.");
    shares = shares.filter((s) => s.id !== id);
  });
}

// Test the connection (POST /shares/test): {ok:true}, or {ok:false, reason, message} for a share that does not answer.
export function testShare(input: { address: string; username?: string; password?: string; guest?: boolean; domain?: string }): Promise<ShareTest> {
  return respond(() => {
    parseAddress(input.address);
    checkSignIn(input.address, input);
    if (input.address.includes("offline")) return { ok: false as const, reason: "unreachable", message: "The share did not answer." };
    return { ok: true as const };
  });
}

// GET /api/v2/shares/address?raw=: how the address reads, before anything is saved. A refused address is invalid_request on raw.
export function readShareAddress(raw: string): Promise<ShareAddress> {
  return respond(() => {
    let a: ParsedAddress;
    try {
      a = parseAddress(raw);
    } catch (e) {
      throw new ApiError("invalid_request", e instanceof Error ? e.message : String(e), "raw");
    }
    return { type: a.type, source: a.source, sub: a.sub, display: a.type === "smb" ? "an SMB share" : "an NFS share" };
  });
}

// Save the share (POST /shares): from now on it is known by this id.
export function createShare(input: { address: string; username?: string; password?: string; guest?: boolean; domain?: string }): Promise<Share> {
  return respond(() => {
    parseAddress(input.address);
    checkSignIn(input.address, input);
    const share = shareOf(String(nextShareId++), input.address, input);
    shares = [...shares, share];
    return share;
  });
}

// A saved share: its type comes from the address, and it is mounted under /var/lib/syp/shares once connected.
function shareOf(id: string, address: string, input: { username?: string; password?: string; guest?: boolean }): Share {
  return {
    id,
    name: address.split("/").filter(Boolean).pop() ?? address,
    type: parseAddress(address).type,
    address,
    username: input.username ?? "",
    guest: !!input.guest,
    hasPassword: !!input.password,
    connected: true,
    point: `/var/lib/syp/shares/${id}`,
    since: new Date().toISOString(),
  };
}

// The preview counts this library's own files: the workflow's share of them, so "of N" matches the library's videos.
export function getPreview(libraryId: string, workflowId: string): Promise<Preview> {
  return respond(() => {
    const lib = findRow(libraryId);
    const p = PREVIEW[workflowId];
    if (!p) throw new ApiError("workflow_not_found", "That workflow doesn't exist.", "workflowId");
    const total = lib.files;
    const wouldConvert = Math.round((total * p.wouldConvert) / p.total);
    // Most of what is left already matches the workflow; a tenth can't get a plan (its result would take the original's name).
    const planFailed = Math.round((total - wouldConvert) * 0.1);
    const skipped = [
      { reason: "nothing_to_do", count: total - wouldConvert - planFailed },
      { reason: "plan_failed", count: planFailed },
    ].filter((s) => s.count > 0);
    return { wouldConvert, total, skipped };
  });
}
