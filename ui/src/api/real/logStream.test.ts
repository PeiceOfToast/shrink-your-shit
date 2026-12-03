// The System log's live tail against a fake stream: resume after the newest line, debug switch, reopen rules, the unread
// counts on warn/error only, and the paused counter's label.
import assert from "node:assert/strict";
import { mock, test } from "node:test";
import { subscribeAppEvents } from "./log.ts";
import { onSummaryChanged } from "../summaryBus.ts";
import { changesUnreadCounts, isNewLine, logStreamPath } from "../logStream.ts";
import { pausedLabel } from "../../pages/logParts.ts";

const line = (seq: number, level = "info") => ({ seq, ts: "2026-12-03T02:00:00.000Z", level, kind: "note", source: "Web", message: `line ${seq}`, jobId: null, libraryId: null, workerId: null });

type Opts = { url: () => string; kinds: readonly string[]; onFrame: (f: { seq: number; kind: string; data: unknown }) => void; onResync: () => void; onOpen?: () => void };

function fakeOpen() {
  const made: { opts: Opts; closed: boolean }[] = [];
  const open = (o: Opts) => {
    const rec = { opts: o, closed: false };
    made.push(rec);
    return () => {
      rec.closed = true;
    };
  };
  return { open: open as never, made };
}

const deliver = (o: Opts, e: ReturnType<typeof line>) => o.onFrame({ seq: e.seq, kind: "log", data: e });

test("the stream opens on the log stream after the given line, with the debug lines when asked", () => {
  const f = fakeOpen();
  const off = subscribeAppEvents(() => {}, { after: 7, detail: true, open: f.open });
  assert.equal(f.made[0].opts.url(), "/api/v2/log/stream?after=7&detail=1");
  assert.deepEqual(f.made[0].opts.kinds, ["log"]);
  off();
  assert.equal(f.made[0].closed, true);
});

test("a reopen resumes after the last line delivered, and a replayed line is not shown twice", () => {
  const f = fakeOpen();
  const got: number[] = [];
  subscribeAppEvents((e) => got.push(e.seq), { after: 2, open: f.open });
  deliver(f.made[0].opts, line(3));
  deliver(f.made[0].opts, line(4));
  deliver(f.made[0].opts, line(4));
  assert.deepEqual(got, [3, 4]);
  assert.equal(f.made[0].opts.url(), "/api/v2/log/stream?after=4", "a reopen asks for what came after line 4");
});

test("the unread counts refresh on a warn or error line only", () => {
  const f = fakeOpen();
  let refreshed = 0;
  const off = onSummaryChanged(() => refreshed++);
  subscribeAppEvents(() => {}, { after: 0, open: f.open });
  deliver(f.made[0].opts, line(1, "info"));
  deliver(f.made[0].opts, line(2, "debug"));
  assert.equal(refreshed, 0);
  deliver(f.made[0].opts, line(3, "warn"));
  deliver(f.made[0].opts, line(4, "error"));
  assert.equal(refreshed, 2);
  off();
});

test("a resync from the server calls the page's resync", () => {
  const f = fakeOpen();
  let resyncs = 0;
  subscribeAppEvents(() => {}, { after: 0, open: f.open, onResync: () => resyncs++ });
  f.made[0].opts.onResync();
  assert.equal(resyncs, 1);
});

test("with no line yet, the stream starts after the newest line the server has", async () => {
  const f = fakeOpen();
  const realFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    assert.equal(url, "/api/v2/log?limit=1");
    return new Response(JSON.stringify({ counts: { info: 1, warn: 0, error: 0 }, items: [line(9)] }), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  try {
    const off = subscribeAppEvents(() => {}, { open: f.open });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(f.made.length, 1);
    assert.equal(f.made[0].opts.url(), "/api/v2/log/stream?after=9");
    off();
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("the stream address and the resume rule", () => {
  assert.equal(logStreamPath(undefined, false), "/api/v2/log/stream?after=0");
  assert.equal(logStreamPath(12, true), "/api/v2/log/stream?after=12&detail=1");
  assert.equal(isNewLine(undefined, { seq: 1 }), true);
  assert.equal(isNewLine(5, { seq: 5 }), false);
  assert.equal(isNewLine(5, { seq: 6 }), true);
  assert.equal(changesUnreadCounts({ level: "warn" }), true);
  assert.equal(changesUnreadCounts({ level: "info" }), false);
});

test("the Follow button counts the lines that arrived while paused", () => {
  assert.equal(pausedLabel(0), "Paused · jump to newest");
  assert.equal(pausedLabel(1), "Paused · 1 new line");
  assert.equal(pausedLabel(4), "Paused · 4 new lines");
});

const settle = async () => {
  for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
};
const okPage = (seqs: number[]) =>
  new Response(JSON.stringify({ counts: { info: seqs.length, warn: 0, error: 0 }, items: seqs.map((n) => line(n)) }), { status: 200, headers: { "Content-Type": "application/json" } });

test("a failed first read retries after 3 s, and then the stream opens", async () => {
  const f = fakeOpen();
  let calls = 0;
  const realFetch = globalThis.fetch;
  globalThis.fetch = (async () => {
    calls++;
    if (calls === 1) throw new Error("network down");
    return okPage([9]);
  }) as typeof fetch;
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    const off = subscribeAppEvents(() => {}, { open: f.open });
    await settle();
    assert.equal(f.made.length, 0, "no stream while the first read has failed");
    mock.timers.tick(2_999);
    await settle();
    assert.equal(calls, 1, "not retried before 3 s");
    mock.timers.tick(1);
    await settle();
    assert.equal(calls, 2);
    assert.equal(f.made.length, 1);
    assert.equal(f.made[0].opts.url(), "/api/v2/log/stream?after=9");
    off();
  } finally {
    mock.timers.reset();
    globalThis.fetch = realFetch;
  }
});

test("an empty page loads once more when the stream attaches, so a line written in between is shown", async () => {
  const f = fakeOpen();
  let resyncs = 0;
  const realFetch = globalThis.fetch;
  globalThis.fetch = (async () => okPage([])) as typeof fetch;
  try {
    const off = subscribeAppEvents(() => {}, { open: f.open, onResync: () => resyncs++ });
    await settle();
    assert.equal(resyncs, 0, "nothing loads before the stream attaches");
    f.made[0].opts.onOpen?.();
    assert.equal(resyncs, 1);
    f.made[0].opts.onOpen?.();
    assert.equal(resyncs, 1, "only the first attach loads");
    off();
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("a page that already has lines does not load again on attach", () => {
  const f = fakeOpen();
  let resyncs = 0;
  subscribeAppEvents(() => {}, { after: 4, open: f.open, onResync: () => resyncs++ });
  f.made[0].opts.onOpen?.();
  assert.equal(resyncs, 0);
});
