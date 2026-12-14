import type { Job } from "../api/types.ts";

// The one place time text is built. The server (and the mock) sends RFC 3339 UTC strings, durations in
// whole milliseconds; every screen formats them here, in the browser's local time.

const MIN = 60_000;
const DAY = 86_400_000;
const pad = (n: number) => String(n).padStart(2, "0");

const startOfDay = (t: number) => {
  const d = new Date(t);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
};

// "14:02"
export function clock(iso: string): string {
  const d = new Date(iso);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// "14:02:10.204"
export function clockPrecise(iso: string): string {
  const d = new Date(iso);
  return `${clock(iso)}:${pad(d.getSeconds())}.${String(d.getMilliseconds()).padStart(3, "0")}`;
}

// "16 Nov" for a day, with no clock.
export function dayOf(iso: string): string {
  return new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short" });
}

// "16 Nov" for a local calendar day given as YYYY-MM-DD. Built from its parts: parsing it as a date string would
// read it as UTC midnight, which shows the day before in zones west of UTC.
export function dayName(ymd: string): string {
  const [y, m, d] = ymd.split("-").map(Number);
  return new Date(y, m - 1, d).toLocaleDateString("en-GB", { day: "numeric", month: "short" });
}

// "today 14:02", "yesterday 22:10", "tomorrow 02:00", or "16 Nov 14:02" for other days.
export function dayClock(iso: string, now = Date.now()): string {
  const diff = Math.round((startOfDay(Date.parse(iso)) - startOfDay(now)) / DAY);
  const word =
    diff === 0 ? "today"
    : diff === -1 ? "yesterday"
    : diff === 1 ? "tomorrow"
    : new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short" });
  return `${word} ${clock(iso)}`;
}

// "just now", "4 min ago", then the day and clock for anything older than an hour.
export function ago(iso: string, now = Date.now()): string {
  const min = Math.floor((now - Date.parse(iso)) / MIN);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  return dayClock(iso, now);
}

// "0:42", "11:48", "1:58:12" for an elapsed time in milliseconds.
export function duration(ms: number): string {
  const s = Math.round(ms / 1000);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  return h > 0 ? `${h}:${pad(m)}:${pad(sec)}` : `${m}:${pad(sec)}`;
}

// "3 min left" (rounded up), or null when there is no estimate.
export function timeLeft(ms: number | null): string | null {
  if (ms == null) return null;
  if (ms < MIN) return "under a minute left";
  return `${Math.ceil(ms / MIN)} min left`;
}

// "14:41" for a time today; "tomorrow 00:20" or "16 Nov 09:05" for another day.
export function clockOrDay(iso: string, now: number): string {
  const text = dayClock(iso, now);
  return text.startsWith("today ") ? clock(iso) : text;
}

// "done about 14:41": when a running job is expected to finish. Null when the estimate is unknown or under a minute
// (the line then says "under a minute left" and shows no clock).
export function doneAbout(etaMs: number | null, now = Date.now()): string | null {
  if (etaMs == null || etaMs < MIN) return null;
  return `done about ${clockOrDay(new Date(now + etaMs).toISOString(), now)}`;
}

// When a busy worker next frees a slot, in words: "free in about 21 min" within the hour, else "free at 16:05" or
// "free tomorrow 00:20". Null when there is no such time, or it has already passed (a stale value would name a time that is gone).
export function freeAbout(busyUntil: string | null, now = Date.now()): string | null {
  if (busyUntil == null) return null;
  const ms = Date.parse(busyUntil) - now;
  if (ms <= 0) return null;
  if (ms < MIN) return "free in under a minute";
  const mins = Math.ceil(ms / MIN); // 59 min 1 s rounds up to 60: that's a clock time, not "about 60 min"
  if (mins < 60) return `free in about ${mins} min`;
  const at = clockOrDay(busyUntil, now);
  return /^\d{1,2}:\d{2}$/.test(at) ? `free at ${at}` : `free ${at}`;
}

// The When column: "from 14:02 · done about 14:41" while running, "queued 13:20", "today 13:10" when skipped,
// "took 6:20" when finished. The ETA is the job's latest progress estimate.
export function jobWhen(job: Job, etaMs: number | null = job.progress?.etaMs ?? null, now = Date.now()): string {
  switch (job.state) {
    case "running": {
      if (!job.startedAt) return "";
      const done = doneAbout(etaMs, now);
      return `from ${clock(job.startedAt)}${done ? ` · ${done}` : ""}`;
    }
    case "waiting":
      return job.queuedAt ? `queued ${clock(job.queuedAt)}` : "";
    case "skipped":
      return job.finishedAt ? dayClock(job.finishedAt) : "";
    default:
      return job.tookMs != null ? `took ${duration(job.tookMs)}` : "";
  }
}
