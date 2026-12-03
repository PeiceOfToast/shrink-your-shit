// The live stream (contract section 5): one EventSource on /api/v2/events, or ?job=<id> for one job's log. The browser
// resumes with Last-Event-ID; a resync frame means the server can't replay, so the open page refetches.
// Frames: id = seq, event = kind, data = JSON. The stream has no pings we can see, so a stale stream is one with no frame.
import type { Summary } from "./types.ts";
import { setConnection } from "./connection.ts";

export type Frame = { seq: number; kind: string; data: unknown };

// The kinds the server sends (workshop's answer, Q2), plus the job-log kinds on ?job= and the live progress frame. The
// "changed" kinds carry {id} (contract: slices/15-rebuild/live-events-api.md): the page refetches what it shows.
export const KINDS = [
  "job.queued", "job.state", "job.done", "job.failed",
  "scan.start", "scan.progress", "scan.end", "library.changed",
  "worker.changed", "worker.encoders", "health.changed", "settings.changed", "workflow.changed", "notify.changed",
  "pairing.changed", "trash.changed", "log.counts",
  "summary", "resync",
  "run_start", "step_start", "step_end", "probe", "decision", "run_end", "progress",
  "worker.encoders",
] as const;

// Parses one SSE message. A frame whose data is not JSON is dropped (null) rather than shown.
export function parseFrame(id: string, kind: string, data: string): Frame | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(data);
  } catch {
    return null;
  }
  const seq = Number(id);
  return { seq: Number.isFinite(seq) ? seq : 0, kind, data: parsed };
}

// The id a "changed" frame names (null when it names none).
function idOf(data: unknown): string | null {
  const id = (data as { id?: unknown } | null)?.id;
  return typeof id === "string" ? id : null;
}

// Which views a frame refreshes; a page's useApi names the views it shows. A job frame that names a library also
// refreshes the libraries (their file lists). progress is live only: it is never stored, and it refreshes no page.
// settings.changed names its section: "settings:<section>" (general, processing, appearance, connections, notifications,
// shares, access, backup, trash, health).
export function viewsFor(kind: string, data?: unknown): string[] {
  if (kind.startsWith("job.")) {
    const lib = (data as { libraryId?: unknown } | null)?.libraryId;
    return ["jobs", "overview", "workers", "worker", ...(typeof lib === "string" ? ["libraries"] : [])];
  }
  if (kind.startsWith("scan.")) return ["libraries", "overview"];
  // Shares are edited on the library page and listed in Settings > Shares.
  // Jobs rows and Trash rows name the library too, so a rename refreshes them as well.
  if (kind === "library.changed") return ["libraries", "overview", "settings:shares", "jobs", "settings:trash"];
  // The queue counts are the overview's; the status line reloads through reloadSummary.
  if (kind === "summary") return ["overview"];
  // The Dashboard shows workers on/off and encoder failures (attention), so it refreshes too.
  if (kind === "worker.changed" || kind === "worker.encoders") return ["workers", "worker", "overview"];
  if (kind === "health.changed") return ["settings:health", "overview"];
  if (kind === "settings.changed") {
    const id = idOf(data);
    return id ? [`settings:${id}`] : [];
  }
  // Library cards name their workflow.
  // Library cards, the Dashboard workflow column and the Jobs rows name the workflow.
  if (kind === "workflow.changed") return ["workflows", "libraries", "overview", "jobs"];
  if (kind === "notify.changed") return ["settings:notifications"];
  // No page reloads on it: AddWorker's code is minted by a POST, so a frame must not run it again (the join request
  // arrives on the open long-poll).
  if (kind === "pairing.changed") return [];
  // The Dashboard shows the saving still in the trash.
  // A warn or error line was written: the status line's new-errors count is read again (live.ts), on every page.
  if (kind === "log.counts") return [];
  if (kind === "trash.changed") return ["settings:trash", "overview"];
  if (kind === "resync") return ["all"];
  return [];
}

// The reconnect rule: no frame or ping for 45 s.
export const STALE_MS = 45_000;
export function isStale(lastFrameAt: number, now: number, limitMs = STALE_MS): boolean {
  return now - lastFrameAt >= limitMs;
}

export type EventSourceLike = {
  addEventListener(name: string, fn: (e: { lastEventId: string; data: string }) => void): void;
  close(): void;
};
type Ctor = new (url: string) => EventSourceLike;

export type EventsOptions = {
  job?: string;
  // The stream's address (default: /api/v2/events, or ?job=). A function is read on each (re)open, so a resumed
  // stream asks for the lines after the last one it delivered.
  url?: string | (() => string);
  // The event kinds to listen for (default: KINDS). resync is always listened for.
  kinds?: readonly string[];
  onFrame: (f: Frame) => void;
  // A resync frame, or a reconnect after a stale stream: the page refetches what it shows.
  onResync: () => void;
  // Each time the stream opens (the first open too). Nothing reads it by default.
  onOpen?: () => void;
  onSummary?: (s: Summary) => void;
  EventSourceCtor?: Ctor;
  clock?: () => number;
  // Schedules the stale check (default: every 5 s). Injected in tests.
  every?: (fn: () => void, ms: number) => () => void;
  // Schedules the reopen after a failed stream (default: once, after 3 s). Injected in tests.
  later?: (fn: () => void, ms: number) => () => void;
};

// Opens the stream and returns close(). A stale stream is closed and reopened, then resynced.
export function openEvents(opts: EventsOptions): () => void {
  const Ctor: Ctor = opts.EventSourceCtor ?? (globalThis.EventSource as unknown as Ctor);
  const clock = opts.clock ?? (() => Date.now());
  const defaultUrl = "/api/v2/events" + (opts.job ? `?job=${encodeURIComponent(opts.job)}` : "");
  const urlFor = (): string => (typeof opts.url === "function" ? opts.url() : opts.url ?? defaultUrl);
  let source: EventSourceLike | null = null;
  let lastFrameAt = clock();
  let closed = false;
  // A failed stream (the server is down: the proxy answers 502) is not retried by the browser, so it is reopened here.
  // Once it opens again after a failure, the page resyncs: it may have missed frames.
  let down = false;
  let cancelRetry: (() => void) | null = null;
  const later = opts.later ?? ((fn, ms) => {
    const t = setTimeout(fn, ms);
    return () => clearTimeout(t);
  });

  const attach = () => {
    const es = new Ctor(urlFor());
    source = es;
    lastFrameAt = clock();
    // The stream opening, a ping or a frame is the server answering: the connection is up again, with no click needed.
    // A ping is liveness only: it resets the stale timer and reaches no page.
    es.addEventListener("open", () => {
      if (closed || source !== es) return;
      setConnection(true);
      opts.onOpen?.();
      if (down) {
        down = false;
        opts.onResync();
      }
    });
    es.addEventListener("error", () => {
      if (closed || source !== es) return;
      // The stream is down: the status line says so until it opens or a frame arrives again.
      setConnection(false);
      down = true;
      es.close();
      source = null;
      cancelRetry = later(() => {
        cancelRetry = null;
        if (!closed) attach();
      }, 3_000);
    });
    es.addEventListener("ping", () => {
      if (closed || source !== es) return;
      lastFrameAt = clock();
      setConnection(true);
    });
    for (const kind of new Set([...(opts.kinds ?? KINDS), "resync"])) {
      es.addEventListener(kind, (e) => {
        if (closed || source !== es) return;
        lastFrameAt = clock();
        setConnection(true);
        if (kind === "resync") {
          opts.onResync();
          return;
        }
        const f = parseFrame(e.lastEventId, kind, e.data);
        if (!f) return;
        if (kind === "summary" && opts.onSummary) opts.onSummary(f.data as Summary);
        opts.onFrame(f);
      });
    }
  };

  attach();
  const stop = (opts.every ?? ((fn, ms) => {
    const t = setInterval(fn, ms);
    return () => clearInterval(t);
  }))(() => {
    if (closed || !source) return;
    if (isStale(lastFrameAt, clock())) {
      source.close();
      attach();
      opts.onResync();
    }
  }, 5_000);

  return () => {
    closed = true;
    stop();
    cancelRetry?.();
    source?.close();
    source = null;
  };
}
