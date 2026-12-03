// The System log's live tail (GET /api/v2/log/stream). The address, the resume rule and the badge rule are here so the
// client (real/log.ts) stays a thin wire over openEvents.
import type { LogEvent } from "./types.ts";

// The lines after `after`, with the debug lines when the page shows them (the server's detail=1).
export function logStreamPath(after: number | undefined, detail: boolean): string {
  const q = [`after=${after ?? 0}`];
  if (detail) q.push("detail=1");
  return `/api/v2/log/stream?${q.join("&")}`;
}

// A reopen can replay the last line the page has: a line at or before the newest one delivered is skipped.
export function isNewLine(lastSeq: number | undefined, e: Pick<LogEvent, "seq">): boolean {
  return lastSeq === undefined || e.seq > lastSeq;
}

// Only a warn or error line changes the unread counts in the status line.
export function changesUnreadCounts(e: Pick<LogEvent, "level">): boolean {
  return e.level === "warn" || e.level === "error";
}
