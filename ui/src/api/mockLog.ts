// The mock System log (page 12 "Data and API"). Lines are the app-wide events of system/logging.md §3.
import type { LogEvent, LogKind, LogLevel, LogPage, LogParams, LogSeen } from "./types.ts";
import { noLibrariesYet, onForcedStateChange, respond } from "./mockState.ts";
import { minsAgo } from "./fixtures/clock.ts";
import { clockPrecise } from "../format/time.ts";
import { notifySummaryChanged } from "./summaryBus.ts";
import { ApiError } from "./errors.ts";
import type { EventsOptions } from "./events.ts";

export const LOG_PAGE_SIZE = 20;

// GET /api/v2/log/sources: the server's list (internal/api/syslog.go logSources), in its order. A line's source is one of these.
export const LOG_SOURCES = ["Scanner", "Web", "Updates", "Notifications", "Health check"];
// The server's page cap (logPageMax). A larger limit is answered with this many lines.
const LOG_PAGE_MAX = 200;

type Draft = {
  ago: number;
  level: LogLevel;
  kind: LogKind;
  source: string;
  message: string;
  jobId?: string;
  libraryId?: string;
  workerId?: string;
  repeat?: { count: number; firstAgo: number; lastAgo: number };
};

const d = (ago: number, level: LogLevel, kind: LogKind, source: string, message: string, rest: Partial<Draft> = {}): Draft => ({
  ago,
  level,
  kind,
  source,
  message,
  ...rest,
});

// Oldest first. Times are minutes before the mock loaded, as the other fixtures are.
const DRAFTS: Draft[] = [
  d(300, "info", "note", "Updates", "Shrink Your Shit started. Version 1.4.0."),
  d(298, "info", "note", "Scanner", "Scan started: Movies.", { libraryId: "movies" }),
  d(296, "info", "note", "Scanner", "Scan finished: Movies. 3 new files.", { libraryId: "movies" }),
  d(285, "info", "note", "Web", "Signed in from 192.168.1.20."),
  d(270, "warn", "note", "Web", "Sign-in failed from 192.168.1.99. The password didn't match."),
  d(250, "info", "note", "Scanner", "Scan started: TV Shows.", { libraryId: "tv" }),
  d(240, "warn", "warning", "Scanner", "Can't read /media/tv/Archive: permission denied.", {
    libraryId: "tv",
    repeat: { count: 41, firstAgo: 240, lastAgo: 200 },
  }),
  d(220, "info", "note", "Scanner", "Scan finished: TV Shows. 12 new files, 1 changed.", { libraryId: "tv" }),
  d(200, "info", "queued", "Scanner", "Queued 12 files from TV Shows.", { libraryId: "tv" }),
  d(180, "info", "note", "Scanner", "NAS box joined.", { workerId: "nas-box" }),
  d(150, "warn", "requeued", "Scanner", "NAS box stopped answering. Its job went back to the queue.", {
    workerId: "nas-box",
    jobId: "j2",
  }),
  d(140, "error", "error", "Scanner", "Wedding.Raw.2018.mov failed at Convert video: the file couldn't be read.", {
    workerId: "this-computer",
    jobId: "j3",
  }),
  d(120, "info", "note", "Health check", "Health check passed."),
  d(100, "error", "notified", "Notifications", "Couldn't send the notification to Discord."),
  d(90, "info", "note", "Web", "Settings changed: Processing."),
  d(80, "warn", "note", "Scanner", "Office PC went offline.", { workerId: "office-pc" }),
  d(60, "info", "notified", "Notifications", "Notification sent: 14 files converted."),
  d(45, "info", "note", "Updates", "Update check: 1.4.0 is the newest version."),
  d(40, "warn", "warning", "Scanner", "The Home videos share isn't connected. Nothing from it is scanned until it is.", {
    libraryId: "home-videos",
  }),
  d(30, "error", "error", "Scanner", "Scan of Home videos stopped: the share isn't connected.", {
    libraryId: "home-videos",
  }),
  d(25, "debug", "note", "Scanner", "Checked 1,204 files in Movies.", { libraryId: "movies" }),
  d(20, "error", "error", "Scanner", "The.Bear.S03E02.1080p.WEB-DL.mkv failed: the new file was shorter than the original.", {
    workerId: "nas-box",
    jobId: "j11",
  }),
  d(10, "error", "error", "Health check", "Health check failed: NAS box shares. The NAS box has been unreachable since 22:10."),
  d(5, "info", "note", "Web", "Signed in from 192.168.1.20."),
  d(2, "info", "queued", "Scanner", "Queued 3 files from Movies.", { libraryId: "movies" }),
];

function toEvent(x: Draft, seq: number): LogEvent {
  return {
    seq,
    ts: minsAgo(x.ago),
    level: x.level,
    kind: x.kind,
    source: x.source,
    message: x.message,
    jobId: x.jobId ?? null,
    libraryId: x.libraryId ?? null,
    workerId: x.workerId ?? null,
    ...(x.repeat ? { repeat: { count: x.repeat.count, firstAt: minsAgo(x.repeat.firstAgo), lastAt: minsAgo(x.repeat.lastAgo) } } : {}),
  };
}

const BASE: LogEvent[] = DRAFTS.map((x, i) => toEvent(x, i + 1));
// Lines that arrive while the page follows the log.
const LIVE: Draft[] = [
  d(0, "info", "note", "Scanner", "Scan finished: TV Shows. 0 new files.", { libraryId: "tv" }),
  d(0, "error", "error", "Health check", "Health check failed: NAS box shares. The NAS box has been unreachable since 22:10."),
  d(0, "info", "note", "Scanner", "Converting started.", { workerId: "this-computer" }),
];
let streamed: LogEvent[] = [];
let nextSeq = BASE.length + 1;

const all = (): LogEvent[] => [...BASE, ...streamed];

// The filter every line goes through. The level is skipped when counting, so each level shows its own count.
function keep(e: LogEvent, p: LogParams, skipLevel: boolean): boolean {
  if (e.level === "debug" && !p.detail) return false;
  if (p.since != null && e.seq <= p.since) return false;
  if (!skipLevel && p.level && e.level !== p.level) return false;
  if (p.source && e.source !== p.source) return false;
  if (p.library && e.libraryId !== p.library) return false;
  if (p.worker && e.workerId !== p.worker) return false;
  if (p.from && Date.parse(e.ts) < Date.parse(p.from)) return false;
  if (p.to && Date.parse(e.ts) > Date.parse(p.to)) return false;
  if (p.q && !e.message.toLowerCase().includes(p.q.toLowerCase())) return false;
  return true;
}

// The server's refusals for a filter (logFilter in internal/api/syslog.go): the same sentence and field for each.
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;
function checkFilter(p: LogParams): void {
  const bad = (message: string, field: string): never => {
    throw new ApiError("invalid_setting", message, field);
  };
  for (const [field, v] of [["source", p.source], ["library", p.library], ["worker", p.worker]] as const) {
    if (v && v.length > 64) bad("Keep this filter under 64 characters.", field);
  }
  if (p.q && p.q.length > 200) bad("Keep the search under 200 characters.", "q");
  if (p.level !== undefined && !["info", "warn", "error"].includes(p.level)) bad("Pick info, warnings or errors.", "level");
  for (const field of ["from", "to"] as const) {
    const v = p[field];
    if (v && (!RFC3339.test(v) || Number.isNaN(Date.parse(v)))) bad("Use a time like 2026-11-28T06:00:00Z.", field);
  }
  if (p.since != null && (!Number.isInteger(p.since) || p.since < 0)) bad("Use the seq of a line you have seen.", "since");
  if (p.before != null && (!Number.isInteger(p.before) || p.before <= 0)) bad("Use the nextBefore from the last page.", "before");
  if (p.limit != null && (!Number.isInteger(p.limit) || p.limit < 1)) bad("Pick from 1 to 200 lines a page.", "limit");
}

export function getLog(params: LogParams = {}): Promise<LogPage> {
  return respond(() => {
    checkFilter(params);
    if (noLibrariesYet()) return { items: [], counts: { info: 0, warn: 0, error: 0 } };
    const counts = { info: 0, warn: 0, error: 0 };
    for (const e of all()) {
      if (keep(e, params, true) && e.level !== "debug") counts[e.level]++;
    }
    const hit = all().filter((e) => keep(e, params, false) && (params.before == null || e.seq < params.before));
    const limit = Math.min(params.limit ?? LOG_PAGE_SIZE, LOG_PAGE_MAX);
    const page = hit.slice(-limit);
    // As the server does: the cursor is the oldest raw line of a full page, so the next older page starts before it.
    return page.length === limit ? { items: page, counts, nextBefore: page[0].seq } : { items: page, counts };
  });
}

export function getLogSources(): Promise<string[]> {
  return respond(() => LOG_SOURCES);
}

// GET /api/v2/log/download: the lines matching the filter, as text in the Job log's download format.
export function getLogDownload(params: LogParams = {}): Promise<string> {
  return respond(() => {
    checkFilter(params);
    const lines = all()
      .filter((e) => keep(e, params, false))
      .map((e) => `${clockPrecise(e.ts)} ${e.level.toUpperCase()} ${e.source} ${e.message}${e.repeat ? ` (the same ${e.repeat.count - 1} more times)` : ""}`);
    return lines.join("\n") + "\n";
  });
}

// What the page passes when it follows the log (the real client reads the same options; see real/log.ts).
export type LogFollow = {
  after?: number;
  detail?: boolean;
  onResync?: () => void;
  open?: (o: EventsOptions) => () => void;
};

// The events stream while the page follows the log: one new line every few seconds.
export function subscribeAppEvents(cb: (e: LogEvent) => void, follow: LogFollow = {}): () => void {
  const shows = (e: LogEvent) => follow.detail || e.level !== "debug";
  // As the server does: the stored lines after `after` come first, then the live ones.
  if (follow.after !== undefined) all().filter((e) => e.seq > (follow.after ?? 0) && shows(e)).forEach(cb);
  let i = 0;
  const timer = setInterval(() => {
    const x = LIVE[i++ % LIVE.length];
    const e = { ...toEvent({ ...x, ago: 0 }, nextSeq++), ts: new Date().toISOString() };
    streamed = [...streamed, e];
    if (shows(e)) cb(e);
    if (e.level === "warn" || e.level === "error") notifySummaryChanged();
  }, 4000);
  return () => clearInterval(timer);
}

// POST /api/v2/log/seen {seq}: opening the page clears the status line's new errors up to that seq.
// The seen line starts at the 22:08 health line (seq 13), so the fixture errors after it (22:28 on) are the new ones.
const START_SEEN = 13;
let seenSeq = START_SEEN;
export function getSeenSeq(): number {
  return seenSeq;
}
export function markLogSeen(seq: number): Promise<LogSeen> {
  return respond(() => {
    seenSeq = Math.max(seenSeq, seq);
    notifySummaryChanged();
    return { seenSeq };
  });
}

// The time of the line the log was last opened past (Summary.seenAt). Null while seenSeq is 0.
export function getSeenAt(): string | null {
  const seq = getSeenSeq();
  return seq ? all().find((e) => e.seq === seq)?.ts ?? null : null;
}

// The status line's "N new errors": error lines after the last seen seq.
export function newErrorCount(): number {
  return all().filter((e) => e.level === "error" && e.seq > seenSeq).length;
}

onForcedStateChange(() => {
  seenSeq = START_SEEN;
});
