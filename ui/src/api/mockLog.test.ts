// The mock's log route answers the server's cursor: a full page carries nextBefore (its oldest seq); a short page doesn't.
import assert from "node:assert/strict";
import { mock, test } from "node:test";
import { readFileSync } from "node:fs";
import { getLog, getLogDownload, getLogSources, subscribeAppEvents } from "./mockLog.ts";
import { ApiError } from "./errors.ts";

test("a full page carries nextBefore = its oldest seq, and paging by it reaches the start with no short cursor", async () => {
  const limit = 5;
  let before: number | undefined;
  let pages = 0;
  for (;;) {
    const p = await getLog({ limit, ...(before != null ? { before } : {}) });
    pages++;
    if (p.nextBefore == null) {
      assert.ok(p.items.length < limit, "a page without a cursor is short");
      break;
    }
    assert.equal(p.items.length, limit, "a page with a cursor is full");
    assert.equal(p.nextBefore, p.items[0].seq, "the cursor is the oldest line's seq");
    before = p.nextBefore;
    assert.ok(pages < 100, "paging ends");
  }
  assert.ok(pages > 1, "the mock log has more than one page");
});

test("a log shorter than one page carries no nextBefore", async () => {
  const p = await getLog({ limit: 100000 });
  assert.equal(p.nextBefore, undefined);
  assert.ok(p.items.length > 0);
});

// The server's source list (internal/api/syslog.go logSources), in its order.
test("the sources are the server's five, in its order, and every line's source is one of them", async () => {
  assert.deepEqual(await getLogSources(), ["Scanner", "Web", "Updates", "Notifications", "Health check"]);
  const page = await getLog({ limit: 200 });
  const listed = new Set(await getLogSources());
  for (const e of page.items) assert.ok(listed.has(e.source), `source ${e.source} is not in the list`);
});

test("no line carries nextAction: the server never sends it", async () => {
  const page = await getLog({ limit: 200 });
  for (const e of page.items) assert.equal("nextAction" in e, false, `seq ${e.seq}`);
});

// Each refusal is the server's sentence on the server's field (logFilter), and nothing is answered.
const refusals: [string, Parameters<typeof getLog>[0], string, string][] = [
  ["a level that is not info, warn or error", { level: "debug" as never }, "Pick info, warnings or errors.", "level"],
  ["a from that is not a time", { from: "yesterday" }, "Use a time like 2026-11-28T06:00:00Z.", "from"],
  ["a to that is not a time", { to: "2026-11-28" }, "Use a time like 2026-11-28T06:00:00Z.", "to"],
  ["a since below zero", { since: -1 }, "Use the seq of a line you have seen.", "since"],
  ["a before of zero", { before: 0 }, "Use the nextBefore from the last page.", "before"],
  ["a limit of zero", { limit: 0 }, "Pick from 1 to 200 lines a page.", "limit"],
  ["a source over 64 characters", { source: "x".repeat(65) }, "Keep this filter under 64 characters.", "source"],
  ["a search over 200 characters", { q: "x".repeat(201) }, "Keep the search under 200 characters.", "q"],
];
for (const [name, params, message, field] of refusals) {
  test(`the log refuses ${name} as the server does`, async () => {
    await assert.rejects(getLog(params), (e: unknown) => e instanceof ApiError && e.code === "invalid_setting" && e.message === message && e.field === field);
    await assert.rejects(getLogDownload(params), (e: unknown) => e instanceof ApiError && e.code === "invalid_setting" && e.field === field);
  });
}


// The page shows the refusal: its load error is written as text (SystemLog's error line), not swallowed.
test("the log page shows the load error as its text", () => {
  const src = readFileSync(new URL("../pages/SystemLog.tsx", import.meta.url), "utf8");
  assert.match(src, /\{log\.error && !log\.data && \(/);
  assert.match(src, /<p>\{log\.error\}<\/p>/);
});

// The cap is only visible past 200 lines. The mock's stream adds a line every 4 s, so 210 ticks put it past the cap.
test("a limit above 200 is answered with exactly 200 lines when the log holds more (the server's cap)", async () => {
  mock.timers.enable({ apis: ["setInterval"] });
  const off = subscribeAppEvents(() => {});
  try {
    for (let i = 0; i < 210; i++) mock.timers.tick(4000);
  } finally {
    off();
    mock.timers.reset();
  }
  const page = await getLog({ limit: 100000 });
  assert.equal(page.items.length, 200);
  assert.ok(page.nextBefore != null, "more lines are older than the page");
});

test("the mock stream replays the stored lines after `after`, and drops debug lines unless detail is asked", async () => {
  const { getLog } = await import("./mockLog.ts");
  const page = await getLog({ limit: 50, detail: true });
  const newest = page.items[page.items.length - 1].seq;
  const got: number[] = [];
  const off = subscribeAppEvents((e) => got.push(e.seq), { after: newest - 2 });
  off();
  assert.deepEqual(got, page.items.filter((e) => e.seq > newest - 2 && e.level !== "debug").map((e) => e.seq));
});
