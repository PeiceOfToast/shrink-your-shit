// Real client, System log (GET /api/v2/log, /log/sources, /log/download, /log/stream; POST /log/seen). The page reads through these once the
// log flag is on (groups.ts). The download is plain text.
import type * as mock from "../mock.ts";
import { query, request, requestText, type Out } from "../http.ts";
import type { LogEvent, LogParams } from "../types.ts";
import { openEvents } from "../events.ts";
import { changesUnreadCounts, isNewLine, logStreamPath } from "../logStream.ts";
import { notifySummaryChanged } from "../summaryBus.ts";
import type { LogFollow } from "../mockLog.ts";

// The server reads detail as 1 (debug lines) or leaves it out; a boolean would go out as "true" and be refused (400).
const logQuery = (params: LogParams) => query({ ...params, detail: params.detail ? 1 : undefined });

export const getLog: typeof mock.getLog = (params = {}) => request<Out<typeof mock.getLog>>("GET", "/log" + logQuery(params));
export const getLogSources: typeof mock.getLogSources = () => request<Out<typeof mock.getLogSources>>("GET", "/log/sources");
export const getLogDownload: typeof mock.getLogDownload = (params = {}) => requestText("/log/download" + logQuery(params));
export const markLogSeen: typeof mock.markLogSeen = (seq) =>
  request<Out<typeof mock.markLogSeen>>("POST", "/log/seen", { seq });

// Follow: the live tail rides the log stream (GET /api/v2/log/stream). It has the events stream's reconnect and stale rules
// (openEvents). It resumes after the newest line the page delivered, and asks for the debug lines when the page shows
// them. A warn or error line refetches the status line's counts. Without `after`, it starts from the newest line now.
export const subscribeAppEvents = (cb: (e: LogEvent) => void, follow: LogFollow = {}): (() => void) => {
  const open = follow.open ?? openEvents;
  let last = follow.after;
  let stopped = false;
  let close: (() => void) | null = null;
  let retry: ReturnType<typeof setTimeout> | undefined;
  // An empty page has no line to resume from, so its newest line is read now, after the page's own load. A line written in
  // between is in neither, so the page loads once more when the stream attaches: that load has the line, and the stream
  // carries the lines after the first one.
  let loadOnOpen = follow.after === undefined;
  const openStream = () => {
    close = open({
      url: () => logStreamPath(last, !!follow.detail),
      kinds: ["log"],
      onOpen: () => {
        if (!loadOnOpen) return;
        loadOnOpen = false;
        follow.onResync?.();
      },
      onFrame: (f) => {
        const e = f.data as LogEvent;
        if (!isNewLine(last, e)) return;
        last = e.seq;
        cb(e);
        if (changesUnreadCounts(e)) notifySummaryChanged();
      },
      onResync: () => follow.onResync?.(),
    });
  };
  const begin = (): void => {
    if (last !== undefined) return openStream();
    getLog({ limit: 1, detail: !!follow.detail })
      .then((p) => {
        if (stopped) return;
        last = p.items.reduce((m, e) => Math.max(m, e.seq), 0);
        openStream();
      })
      .catch(() => {
        if (!stopped) retry = setTimeout(begin, 3_000);
      });
  };
  begin();
  return () => {
    stopped = true;
    if (retry) clearTimeout(retry);
    close?.();
  };
};
