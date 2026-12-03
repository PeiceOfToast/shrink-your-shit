// The real client's request paths and bodies, with a stubbed fetch (no server). Every call carries X-SYP: 1 and same-origin.
import assert from "node:assert/strict";
import { mock, test } from "node:test";
import { readFileSync } from "node:fs";
import { request } from "../http.ts";
import { ApiError } from "../errors.ts";
import { convertAgain, getJobNeighbours, getJobs, getOnDisk, runJobsAction } from "./jobs.ts";
import { getJobEvents } from "./events.ts";
import { getLibraries, createLibrary, patchLibrary, deleteLibrary, getPreview, testShare, createShare, reconnectShare, getShares, deleteShare } from "./libraries.ts";
import { getLog, getLogSources, getLogDownload, markLogSeen, subscribeAppEvents } from "./log.ts";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { PREVIEW } from "../fixtures/libraries.ts";
import { getWorkers, getWorker, patchWorker, pauseWorker, resumeWorker, removeWorker, createPairing, waitForJoinRequest, allowJoinRequest, denyJoinRequest, testWorkerPath, waitForPathTest, testEncoders, drainAllWorkers, startAllWorkers } from "./workers.ts";
import { getSettings, patchSettings, getDoctor, runHealthFix, getBackups, createBackup, deleteBackup, downloadBackup, previewBackup, applyBackup, getNotifications, patchNotifications, getNotifyEvents, createTarget, patchTarget, deleteTarget, testTarget, getIntegrations, createIntegration, patchIntegration, deleteIntegration, testIntegration } from "./settings.ts";
import { changePassword, getToken, rotateToken } from "./access.ts";
import { getTrash, restoreTrash } from "./trash.ts";
import { getAttention, getOverview, runAction } from "./overview.ts";
import { createDraft, deleteWorkflow, duplicateWorkflow, exportWorkflow, importWorkflow, getFlow, getGuideAnswers, guidePreview, listWorkflows, publishFlow, putAnswers, putDraft, tryFlow, validateFlow } from "./workflows.ts";

type Call = { url: string; init: RequestInit };
const realFetch = globalThis.fetch;

function stub(status: number, body: string, contentType = "application/json"): Call[] {
  const calls: Call[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(body, { status, headers: { "Content-Type": contentType } });
  }) as typeof fetch;
  return calls;
}

test.afterEach(() => {
  globalThis.fetch = realFetch;
});

test("a read goes to /api/v2 with X-SYP and same-origin credentials, and parses the body", async () => {
  const calls = stub(200, "[]");
  assert.deepEqual(await getLibraries(), []);
  assert.equal(calls[0].url, "/api/v2/libraries");
  assert.equal(calls[0].init.method, "GET");
  assert.equal(calls[0].init.credentials, "same-origin");
  assert.equal((calls[0].init.headers as Record<string, string>)["X-SYP"], "1");
  assert.equal(calls[0].init.body, undefined);
});

test("a write sends its JSON body with the content type", async () => {
  const calls = stub(200, JSON.stringify({ id: "lib-1" }));
  await createLibrary({ name: "Movies", path: "/media/movies" } as never);
  assert.equal(calls[0].init.method, "POST");
  assert.equal((calls[0].init.headers as Record<string, string>)["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { name: "Movies", path: "/media/movies" });
});

test("the job list sends only the values that are set", async () => {
  const calls = stub(200, JSON.stringify({ items: [], next: null, counts: {} }));
  await getJobs({ state: "running", limit: 5, worker: undefined } as never);
  assert.equal(calls[0].url, "/api/v2/jobs?state=running&limit=5");
});

test("job actions post {action, ids}, and run again posts to the job's own route with no body", async () => {
  const calls = stub(200, JSON.stringify({ done: ["j-1"], refused: [] }));
  await runJobsAction("retry", ["j-1"]);
  assert.equal(calls[0].url, "/api/v2/jobs/actions");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { action: "retry", ids: ["j-1"] });
  const again = stub(200, "{}");
  await convertAgain("j 1");
  assert.equal(again[0].url, "/api/v2/jobs/j%201/convert-again");
  assert.equal(again[0].init.method, "POST");
  assert.equal(again[0].init.body, undefined);
});

test("on-disk asks the job's own route, with the id encoded", async () => {
  const calls = stub(200, JSON.stringify({ checkedAt: "2026-12-03T05:00:00Z", path: "/m/x.mkv", exists: false, sizeBytes: null, modifiedAt: null, video: null, matches: "missing" }));
  await getOnDisk("j 1");
  assert.equal(calls[0].url, "/api/v2/jobs/j%201/on-disk");
});

test("neighbours take the state as a query value, and the overview is its own route", async () => {
  const calls = stub(200, JSON.stringify({ prev: null, next: null }));
  await getJobNeighbours("j-1", "done");
  assert.equal(calls[0].url, "/api/v2/jobs/j-1/neighbours?state=done");
  stub(200, "{}");
  await getOverview();
});

test("a job's events ask for the current attempt only (?attempt=N); no attempt, or 0, asks for all", async () => {
  const withAttempt = stub(200, "[]");
  await getJobEvents("j-1", 2);
  assert.equal(withAttempt[0].url, "/api/v2/jobs/j-1/events?attempt=2");
  const noAttempt = stub(200, "[]");
  await getJobEvents("j-1");
  assert.equal(noAttempt[0].url, "/api/v2/jobs/j-1/events");
  const zero = stub(200, "[]");
  await getJobEvents("j-1", 0);
  assert.equal(zero[0].url, "/api/v2/jobs/j-1/events");
});

test("needs attention is its own route, so the Dashboard never shows the mock's rows beside real data", async () => {
  const calls = stub(200, "[]");
  assert.deepEqual(await getAttention(), []);
  assert.equal(calls[0].url, "/api/v2/attention");
});

test("an error envelope becomes an ApiError with its code, message and field", async () => {
  stub(400, JSON.stringify({ error: { code: "invalid_path", message: "Pick a folder.", field: "path" } }));
  await assert.rejects(getLibraries(), (e: unknown) => e instanceof ApiError && e.code === "invalid_path" && e.message === "Pick a folder." && e.field === "path");
});

test("a non-JSON error becomes ApiError unreachable", async () => {
  stub(502, "<html>bad gateway</html>", "text/html");
  await assert.rejects(getLibraries(), (e: unknown) => e instanceof ApiError && e.code === "unreachable");
});

test("a network failure becomes ApiError unreachable", async () => {
  globalThis.fetch = (async () => {
    throw new TypeError("fetch failed");
  }) as typeof fetch;
  await assert.rejects(request("GET", "/summary"), (e: unknown) => e instanceof ApiError && e.code === "unreachable");
});

// The workflows group: the editor's routes and bodies, the guided builder's, and the export that has no route yet.
test("the workflow calls use the editor's routes and bodies", async () => {
  const flow = { name: "Holidays", description: "", steps: [] };
  let calls = stub(200, JSON.stringify({ flow, rev: 1, fitsGuided: false }));
  await getFlow("7");
  assert.equal(calls[0].url, "/api/v2/workflows/7");
  assert.equal(calls[0].init.method, "GET");

  calls = stub(200, JSON.stringify({ rev: 2 }));
  await putDraft("7", flow as never, 1);
  assert.equal(calls[0].url, "/api/v2/workflows/7/draft");
  assert.equal(calls[0].init.method, "PUT");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { flow, baseRev: 1 });

  calls = stub(200, JSON.stringify({ rev: 2, published: true }));
  assert.deepEqual(await publishFlow("7", flow as never), { rev: 2, published: true });
  assert.equal(calls[0].url, "/api/v2/workflows/7/publish");

  // The check is pure, so the route takes the flow and any id; an unsaved draft checks too.
  calls = stub(200, JSON.stringify({ problems: [], disabled: [], summaries: {} }));
  assert.deepEqual(await validateFlow(flow as never), { problems: [], disabled: [], summaries: {} });
  assert.equal(calls[0].url, "/api/v2/workflows/0/validate");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { flow });

  calls = stub(201, JSON.stringify({ id: "8", rev: 1 }));
  await createDraft({ name: "Holidays", description: "Smaller files", flow: flow as never });
  assert.equal(calls[0].url, "/api/v2/workflows");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { name: "Holidays", description: "Smaller files", flow });

  // The guided page's create carries answers and no flow.
  calls = stub(201, JSON.stringify({ id: "9", rev: 1 }));
  assert.deepEqual(await createDraft({ name: "Holidays", answers: { smaller: true } }), { id: "9", rev: 1 });
  assert.equal(calls[0].url, "/api/v2/workflows");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { name: "Holidays", answers: { smaller: true } });
});

test("the guided builder's answers and preview use the routes the server has", async () => {
  const flow = { name: "Holidays", description: "", steps: [] };
  let calls = stub(200, JSON.stringify({ answers: { quality: 3 }, fitsGuided: true }));
  assert.deepEqual(await getGuideAnswers("new"), { answers: { quality: 3 }, fitsGuided: true });
  assert.equal(calls[0].url, "/api/v2/workflows/new/answers");
  assert.equal(calls[0].init.method, "GET");

  calls = stub(200, JSON.stringify({ answers: { quality: 4 }, fitsGuided: false }));
  await getGuideAnswers("7");
  assert.equal(calls[0].url, "/api/v2/workflows/7/answers");

  calls = stub(200, JSON.stringify({ flow, rev: 2 }));
  assert.deepEqual(await putAnswers("7", { quality: 4 }, 1), { flow, rev: 2 });
  assert.equal(calls[0].url, "/api/v2/workflows/7/answers");
  assert.equal(calls[0].init.method, "PUT");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { answers: { quality: 4 }, baseRev: 1 });

  // The preview is pure and saves nothing, so any workflow may ask it.
  calls = stub(200, JSON.stringify({ sentences: ["Converts video."], flow, problems: [], disabled: [] }));
  assert.deepEqual(await guidePreview({ quality: 4 }), { sentences: ["Converts video."], flow, problems: [], disabled: [] });
  assert.equal(calls[0].url, "/api/v2/workflows/preview");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { answers: { quality: 4 } });

  // Try on one file sends the page's own flow and the file's full path, and answers the lines as they came.
  const lines = [{ stepId: "video", text: "Video: about 3 s." }, { stepId: "save", text: "Size: 1.9 GB (now 4.6 GB)." }];
  calls = stub(200, JSON.stringify({ lines }));
  const stop = new AbortController();
  assert.deepEqual(await tryFlow(flow as never, "/videos/holiday.mkv", stop.signal), { lines });
  assert.equal(calls[0].url, "/api/v2/workflows/try");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { flow, file: "/videos/holiday.mkv" });
  // The page's Stop is the request's signal: the fetch is the one a Stop can abort.
  assert.equal(calls[0].init.signal, stop.signal);
});

test("the list, duplicate and delete use the routes the server has", async () => {
  let calls = stub(200, "[]");
  assert.deepEqual(await listWorkflows(), []);
  assert.equal(calls[0].url, "/api/v2/workflows");

  calls = stub(200, JSON.stringify({ id: "9", name: "Holidays copy" }));
  await duplicateWorkflow("7");
  assert.equal(calls[0].url, "/api/v2/workflows/7/duplicate");
  assert.equal(calls[0].init.method, "POST");

  calls = stub(200, JSON.stringify({ ok: true }));
  assert.deepEqual(await deleteWorkflow("7"), { ok: true });
  assert.equal(calls[0].url, "/api/v2/workflows/7");
  assert.equal(calls[0].init.method, "DELETE");
});

test("settings: GET the whole document, PATCH only the changed fields nested by group, a refusal keeps its field", async () => {
  let calls = stub(200, JSON.stringify({ general: { languages: [] } }));
  await getSettings();
  assert.equal(calls[0].url, "/api/v2/settings");
  assert.equal(calls[0].init.method, "GET");
  calls = stub(200, JSON.stringify({ general: { languages: ["eng"] } }));
  await patchSettings({ general: { languages: ["eng"] } });
  assert.equal(calls[0].url, "/api/v2/settings");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(calls[0].init.body as string), { general: { languages: ["eng"] } });
  stub(400, JSON.stringify({ error: { code: "invalid_setting", field: "general.languages", message: "Use three-letter codes like eng, ger, fra." } }));
  await assert.rejects(patchSettings({ general: { languages: ["english"] } }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_setting" && e.field === "general.languages");
});

test("trash: GET the list, POST a restore by id, a refusal keeps its code", async () => {
  let calls = stub(200, JSON.stringify([{ id: "7", file: "a.mkv", library: "Films", trashedAt: "2026-11-27T10:00:00Z", daysLeft: 6 }]));
  const items = await getTrash();
  assert.equal(calls[0].url, "/api/v2/trash");
  assert.equal(calls[0].init.method, "GET");
  assert.equal(items[0].daysLeft, 6);
  calls = stub(200, JSON.stringify({ ok: true }));
  await restoreTrash("7");
  assert.equal(calls[0].url, "/api/v2/trash/7/restore");
  assert.equal(calls[0].init.method, "POST");
  stub(409, JSON.stringify({ error: { code: "original_gone", message: "The original isn't in the trash folder any more." } }));
  await assert.rejects(restoreTrash("7"), (e: unknown) => e instanceof ApiError && e.code === "original_gone");
});

test("saving a library sends PATCH with the changes and returns the library", async () => {
  const calls = stub(200, JSON.stringify({ id: "2", name: "Films", watch: "daily" }));
  const out = await patchLibrary("2", { name: "Films", watch: "daily" });
  assert.equal(calls[0].url, "/api/v2/libraries/2");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { name: "Films", watch: "daily" });
  assert.equal(out.name, "Films");
});

test("a folder the server refuses shows its sentence on the path field", async () => {
  stub(400, JSON.stringify({ error: { code: "invalid_request", message: "Another library already watches this folder. Choose a different folder.", field: "path" } }));
  await assert.rejects(patchLibrary("2", { path: "/media/movies" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_request" && e.field === "path" && e.message === "Another library already watches this folder. Choose a different folder.");
});

test("removing a library sends DELETE and returns ok", async () => {
  const calls = stub(200, '{"ok":true}');
  assert.deepEqual(await deleteLibrary("2"), { ok: true });
  assert.equal(calls[0].url, "/api/v2/libraries/2");
  assert.equal(calls[0].init.method, "DELETE");
});

// Settings > Access against the server: the password (204), the token (get and rotate), with the goldens' bodies.
const accessGolden = (name: string) => JSON.parse(readFileSync(new URL(`../../../../internal/api/testdata/contract/${name}`, import.meta.url), "utf8"));

test("changing the password posts it and expects a 204 with nothing back", async () => {
  const calls: { url: string; init: RequestInit }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  assert.equal(await changePassword("correct horse battery"), null);
  assert.equal(calls[0].url, "/api/v2/access/password");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { password: "correct horse battery" });
});

test("a password the server refuses shows its sentence on the password field", async () => {
  stub(400, JSON.stringify({ error: { code: "password_too_short", message: "Use at least 8 characters.", field: "password" } }));
  await assert.rejects(changePassword("short"), (e: unknown) =>
    e instanceof ApiError && e.code === "password_too_short" && e.field === "password" && e.message === "Use at least 8 characters.");
});

test("the access token is read from its path, and has the golden's shape", async () => {
  const golden = accessGolden("access-token.json");
  const calls = stub(200, JSON.stringify(golden.body));
  const out = await getToken();
  assert.equal(calls[0].url, "/api/v2/access/token");
  assert.equal(calls[0].init.method, "GET");
  assert.deepEqual(Object.keys(out), Object.keys(golden.body));
});

test("no token yet is the server's no_token refusal", async () => {
  stub(404, JSON.stringify({ error: { code: "no_token", message: "There is no access token yet." } }));
  await assert.rejects(getToken(), (e: unknown) => e instanceof ApiError && e.code === "no_token");
});

test("rotating the token posts to its path and answers the new token", async () => {
  const golden = accessGolden("access-token-rotate.json");
  const calls = stub(200, JSON.stringify(golden.body));
  const out = await rotateToken();
  assert.equal(calls[0].url, "/api/v2/access/token/rotate");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(Object.keys(out), Object.keys(golden.body));
});

// The System log: the request's parameters and paths, and the replies (the goldens' bodies, read from the contract testdata).
const golden = (name: string) => JSON.parse(readFileSync(new URL(`../../../../internal/api/testdata/contract/${name}`, import.meta.url), "utf8")).body;

test("the log page sends its filters as the server reads them: level, source by display name, before, limit", async () => {
  const calls = stub(200, JSON.stringify(golden("log.json")));
  const page = await getLog({ level: "warn", source: "Web", before: 12, limit: 20 });
  assert.equal(calls[0].url, "/api/v2/log?level=warn&source=Web&before=12&limit=20");
  assert.equal(calls[0].init.method, "GET");
  assert.deepEqual(page, golden("log.json"));
});

test("debug lines go out as detail=1, never detail=true (the server refuses true with a 400)", async () => {
  const on = stub(200, JSON.stringify(golden("log.json")));
  await getLog({ limit: 1, detail: true });
  assert.equal(on[0].url, "/api/v2/log?limit=1&detail=1");
  const off = stub(200, JSON.stringify(golden("log.json")));
  await getLog({ limit: 1, detail: false });
  assert.equal(off[0].url, "/api/v2/log?limit=1");
});

test("the log page with no filters asks for the bare path", async () => {
  const calls = stub(200, JSON.stringify(golden("log.json")));
  await getLog();
  assert.equal(calls[0].url, "/api/v2/log");
});

test("the log's sources are the names the server lists", async () => {
  const calls = stub(200, JSON.stringify(golden("log-sources.json")));
  assert.deepEqual(await getLogSources(), golden("log-sources.json"));
  assert.equal(calls[0].url, "/api/v2/log/sources");
});

test("the log download is the plain text the server sends, with the same filters", async () => {
  const calls = stub(200, "2026-11-28 06:00 scan started\n", "text/plain");
  assert.equal(await getLogDownload({ level: "error" }), "2026-11-28 06:00 scan started\n");
  assert.equal(calls[0].url, "/api/v2/log/download?level=error");
});

test("marking the log seen posts the seq and answers the seen seq, as the golden does", async () => {
  const calls = stub(200, JSON.stringify(golden("log-seen.json")));
  const out = await markLogSeen(3);
  assert.equal(calls[0].url, "/api/v2/log/seen");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { seq: 3 });
  assert.deepEqual(out, golden("log-seen.json"));
});

// Follow: the page polls the log every 4 s (fake timers here). Lines are oldest first; the first poll only remembers.
const logItem = (seq: number) => ({ seq, ts: "2026-11-28T07:30:00Z", level: "info", kind: "note", source: "Web", message: `line ${seq}`, jobId: null, libraryId: null, workerId: null });
const logPage = (seqs: number[]) => JSON.stringify({ counts: { info: seqs.length, warn: 0, error: 0 }, items: seqs.map(logItem) });
const settle = async () => {
  for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
};

test("Follow: the first poll remembers the newest line, later polls emit only newer lines in order, and unsubscribing stops the polling", async () => {
  const replies = [logPage([1, 2, 3]), logPage([1, 2, 3, 5, 4])];
  const calls: string[] = [];
  globalThis.fetch = (async (url: string) => {
    calls.push(url);
    const body = replies[Math.min(calls.length - 1, replies.length - 1)];
    return new Response(body, { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  mock.timers.enable({ apis: ["setInterval"] });
  try {
    const got: number[] = [];
    const off = subscribeAppEvents((e) => got.push(e.seq));
    await settle();
    assert.deepEqual(got, [], "the first poll emits nothing");
    assert.equal(calls[0], "/api/v2/log?limit=50&detail=1");
    mock.timers.tick(4000);
    await settle();
    assert.deepEqual(got, [4, 5], "later polls emit only the newer lines, oldest first");
    off();
    const polls = calls.length;
    mock.timers.tick(12000);
    await settle();
    assert.equal(calls.length, polls, "unsubscribing stops the polling");
  } finally {
    mock.timers.reset();
  }
});

test("Follow: a failed poll is skipped, and the next poll emits what it missed", async () => {
  const replies: (string | Error)[] = [logPage([1]), new Error("network down"), logPage([1, 2])];
  let n = 0;
  globalThis.fetch = (async () => {
    const r = replies[Math.min(n++, replies.length - 1)];
    if (r instanceof Error) throw r;
    return new Response(r, { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  mock.timers.enable({ apis: ["setInterval"] });
  try {
    const got: number[] = [];
    const off = subscribeAppEvents((e) => got.push(e.seq));
    await settle();
    mock.timers.tick(4000);
    await settle();
    assert.deepEqual(got, [], "the failed poll emits nothing and is not an error");
    mock.timers.tick(4000);
    await settle();
    assert.deepEqual(got, [2]);
    off();
  } finally {
    mock.timers.reset();
  }
});

test("the log download sends the debug switch as detail=1", async () => {
  const calls = stub(200, "line\n", "text/plain");
  assert.equal(await getLogDownload({ detail: true }), "line\n");
  assert.equal(calls[0].url, "/api/v2/log/download?detail=1");
});

// The share goldens (internal/api/testdata/contract, written by the Go contract test): the body each route answers with.
const GOLDEN = join(dirname(fileURLToPath(import.meta.url)), "../../../../internal/api/testdata/contract");
const shareGolden = (name: string) => JSON.stringify((JSON.parse(readFileSync(join(GOLDEN, `${name}.json`), "utf8")) as { body: unknown }).body);

test("testing a share posts username, not user, and a working share answers {ok:true}", async () => {
  const calls = stub(200, shareGolden("share-test"));
  assert.deepEqual(await testShare({ address: "//nas/media", username: "viewer", password: "share-password" }), { ok: true });
  assert.equal(calls[0].url, "/api/v2/shares/test");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { address: "//nas/media", username: "viewer", password: "share-password" });
});

test("a share that does not answer is a 200 with ok:false, not an error", async () => {
  stub(200, shareGolden("share-test-failed"));
  assert.deepEqual(await testShare({ address: "//offline/media" }), { ok: false, reason: "unreachable", message: "The share did not answer." });
});

test("saving a share posts to /shares and returns the Share with its id", async () => {
  const calls = stub(201, shareGolden("share-post"));
  const share = await createShare({ address: "//nas/media", username: "viewer", password: "share-password" });
  assert.equal(share.id, "1");
  assert.equal(share.username, "viewer");
  assert.equal(calls[0].url, "/api/v2/shares");
  assert.equal(calls[0].init.method, "POST");
});

test("reconnecting a share posts to its own id, not the library's", async () => {
  const calls = stub(200, shareGolden("share-reconnect"));
  const share = await reconnectShare("1");
  assert.equal(share.connected, true);
  assert.equal(calls[0].url, "/api/v2/shares/1/reconnect");
  assert.equal(calls[0].init.method, "POST");
});

// The library preview: the server's preview of a workflow on a library, against the golden (type Preview).
test("the library preview is read from its path with the workflow, and has the golden's shape", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/library-preview.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(golden));
  const out = await getPreview("2", "wf-1");
  assert.equal(calls[0].url, "/api/v2/libraries/2/preview?workflowId=wf-1");
  assert.equal(calls[0].init.method, "GET");
  assert.deepEqual(out, golden);
});

test("the sample preview's skipped reasons are the server's reason codes", () => {
  const codes = new Set(["nothing_to_do", "plan_failed", "workflow_missing", "unknown"]);
  const fixtures = [...Object.values(PREVIEW)];
  for (const p of fixtures) for (const s of p.skipped) assert.ok(codes.has(s.reason), s.reason);
});

test("the workers list and one worker are GETs of their paths", async () => {
  const calls = stub(200, "[]");
  assert.deepEqual(await getWorkers(), []);
  assert.equal(calls[0].url, "/api/v2/workers");
  assert.equal(calls[0].init.method, "GET");
  stub(200, "{}");
  await getWorker("local");
});

test("saving a worker's settings sends PATCH with only the changed fields, and returns the worker", async () => {
  const calls = stub(200, JSON.stringify({ id: "local", slots: 2 }));
  const out = await patchWorker("local", { slots: 2, hours: { from: "22:00", to: "06:00" } });
  assert.equal(calls[0].url, "/api/v2/workers/local");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { slots: 2, hours: { from: "22:00", to: "06:00" } });
  assert.equal(out.slots, 2);
});

test("a worker setting the server refuses shows the server's sentence on its field", async () => {
  stub(400, JSON.stringify({ error: { code: "invalid_setting", message: "Files at once is at least 1.", field: "slots" } }));
  await assert.rejects(patchWorker("local", { slots: 0 }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_setting" && e.field === "slots" && e.message === "Files at once is at least 1.");
});

// A 204 has no body (Response refuses one), so its stub is separate.
function noContent(): Call[] {
  const calls: Call[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  return calls;
}

// Add worker and Remove (page 10, #992): each call's method, path and body, the goldens' shapes back, and the server's
// sentences where it refuses.
const workerGolden = (name: string) => JSON.parse(readFileSync(new URL(`../../../../internal/api/testdata/contract/${name}`, import.meta.url), "utf8")).body;

test("Add worker posts for a code and returns the golden pairing", async () => {
  const golden = workerGolden("worker-pairing.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await createPairing(), golden);
  assert.equal(calls[0].url, "/api/v2/workers/pairings");
  assert.equal(calls[0].init.method, "POST");
});

test("the wait for a join request is a GET on the pairing, and answers the request", async () => {
  const calls = stub(200, JSON.stringify({ id: "j1", name: "Den PC", address: "10.0.0.1" }));
  assert.deepEqual(await waitForJoinRequest("p1"), { id: "j1", name: "Den PC", address: "10.0.0.1" });
  assert.equal(calls[0].url, "/api/v2/workers/pairings/p1/join-request");
  assert.equal(calls[0].init.method, "GET");
});

test("an expired code (410) reaches the page with the server's sentence", async () => {
  stub(410, JSON.stringify({ error: { code: "pairing_expired", message: "The code has expired. Make a new one." } }));
  await assert.rejects(waitForJoinRequest("p1"), (e: unknown) =>
    e instanceof ApiError && e.code === "pairing_expired" && e.message === "The code has expired. Make a new one.");
});

test("Allow posts to the join request and answers the worker's row; Deny posts and expects a 204", async () => {
  const golden = workerGolden("worker-allow.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await allowJoinRequest("j1"), golden);
  assert.equal(calls[0].url, "/api/v2/workers/join-requests/j1/allow");
  assert.equal(calls[0].init.method, "POST");
  const deny = noContent();
  assert.equal(await denyJoinRequest("j1"), null);
  assert.equal(deny[0].url, "/api/v2/workers/join-requests/j1/deny");
  assert.equal(deny[0].init.method, "POST");
});

test("Remove deletes the worker and expects a 204; the server's sentence reaches the dialog", async () => {
  const calls = noContent();
  assert.equal(await removeWorker("w1"), null);
  assert.equal(calls[0].url, "/api/v2/workers/w1");
  assert.equal(calls[0].init.method, "DELETE");
  stub(409, JSON.stringify({ error: { code: "online", message: "Stop the worker before you remove it." } }));
  await assert.rejects(removeWorker("w1"), (e: unknown) =>
    e instanceof ApiError && e.code === "online" && e.message === "Stop the worker before you remove it.");
  stub(409, JSON.stringify({ error: { code: "local_worker", message: "This computer can't be removed." } }));
  await assert.rejects(removeWorker("local"), (e: unknown) =>
    e instanceof ApiError && e.code === "local_worker" && e.message === "This computer can't be removed.");
});

// The folder test on a paired machine (page 10, #997): the POST starts it, and the wait reads the worker until that
// library's test leaves pending. A server answer stops the wait; only a dropped connection is tried again.
// Answers each request in turn: a [status, body] pair, or "down" for a dropped connection.
function inTurn(...turns: ([number, string] | "down")[]): Call[] {
  const calls: Call[] = [];
  let i = 0;
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    const t = turns[Math.min(i++, turns.length - 1)];
    if (t === "down") throw new TypeError("fetch failed");
    return new Response(t[1], { status: t[0], headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return calls;
}
const libTest = (state: string) => JSON.stringify({ libraries: [{ libraryId: "2", test: { state } }] });

test("starting a folder test posts the library and answers pending", async () => {
  const calls = stub(200, JSON.stringify({ state: "pending" }));
  assert.deepEqual(await testWorkerPath("w1", "2"), { state: "pending" });
  assert.equal(calls[0].url, "/api/v2/workers/w1/paths/test");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { libraryId: "2" });
});

test("the offline and 'tick first' refusals reach the page as the server writes them", async () => {
  stub(409, JSON.stringify({ error: { code: "worker_offline", message: "This worker is offline, so its folder can't be checked." } }));
  await assert.rejects(testWorkerPath("w1", "2"), (e: unknown) =>
    e instanceof ApiError && e.code === "worker_offline" && e.message === "This worker is offline, so its folder can't be checked.");
  stub(400, JSON.stringify({ error: { code: "invalid_setting", message: "Tick the library first.", field: "libraryId" } }));
  await assert.rejects(testWorkerPath("w1", "2"), (e: unknown) =>
    e instanceof ApiError && e.field === "libraryId" && e.message === "Tick the library first.");
});

test("the wait reads the worker until the library's test leaves pending", async () => {
  const calls = inTurn([200, libTest("pending")], [200, libTest("ok")]);
  assert.deepEqual(await waitForPathTest("w1", "2"), { state: "ok" });
  assert.equal(calls[0].url, "/api/v2/workers/w1");
  assert.equal(calls[0].init.method, "GET");
  assert.equal(calls.length, 2);
});

test("a server answer on the wait stops it and reaches the page; no second read", async () => {
  const calls = inTurn([404, JSON.stringify({ error: { code: "worker_not_found", message: "That worker doesn't exist." } })]);
  await assert.rejects(waitForPathTest("w1", "2"), (e: unknown) =>
    e instanceof ApiError && e.code === "worker_not_found" && e.message === "That worker doesn't exist.");
  assert.equal(calls.length, 1);
});

test("a dropped connection on the wait is tried again", async () => {
  const calls = inTurn("down", [200, libTest("ok")]);
  assert.deepEqual(await waitForPathTest("w1", "2"), { state: "ok" });
  assert.equal(calls.length, 2);
});

test("stopping the wait ends it, and no later read is sent", async () => {
  const calls = inTurn([200, libTest("pending")]);
  const stop = new AbortController();
  const wait = waitForPathTest("w1", "2", stop.signal);
  stop.abort();
  await assert.rejects(wait, { name: "AbortError" });
  assert.equal(calls.length, 1);
});

test("worker actions the server has no route for say so, and send nothing", async () => {
  const cases: [string, () => Promise<unknown>, string][] = [
    ["encoder test", () => testEncoders("local"), "Testing the encoders isn't connected yet."],
  ];
  for (const [name, call, message] of cases) {
    const calls = stub(200, "{}");
    await assert.rejects(call(), { code: "not_yet", message }, name);
    assert.equal(calls.length, 0, name);
  }
});

test("a Needs attention action sends its own method, path and body once, under /api/v2", async () => {
  const calls = stub(200, '{"line":"Retry started."}');
  const out = await runAction("POST", "/api/v2/jobs/actions", { action: "retry", ids: ["j1", "j2"] });
  assert.equal(calls[0].url, "/api/v2/jobs/actions");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { action: "retry", ids: ["j1", "j2"] });
  assert.deepEqual(out, { line: "Retry started." });
});

test("an action with no line in its reply shows nothing", async () => {
  stub(200, "null");
  assert.deepEqual(await runAction("POST", "/api/v2/jobs/actions", { action: "retry", ids: [] }), {});
});

test("an action path outside /api/v2 is refused, and nothing is sent", async () => {
  const calls = stub(200, "{}");
  await assert.rejects(runAction("POST", "/jobs/actions", {}), (e: unknown) => e instanceof ApiError && e.code === "invalid_request");
  assert.equal(calls.length, 0);
});

test("a Needs attention action where every item is refused shows the refusal, not done", async () => {
  stub(200, JSON.stringify({ done: [], refused: [{ id: "j1", code: "job_busy", message: "Still running." }] }));
  await assert.rejects(runAction("POST", "/api/v2/jobs/actions", { action: "retry", ids: ["j1"] }), (e: unknown) =>
    e instanceof ApiError && e.code === "job_busy" && e.message === "Still running.");
});

// Settings > Health against the server: the checks, and a check's fix. The encoder test's fix waits for its run on the
// worker, then reads the checks again (retest), so the page shows the result, not the run's answer.
const doctorBody = () => JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/doctor.json", import.meta.url), "utf8")).body;

// A fetch that answers each request from its own queue, and records the calls in order.
function route(map: Record<string, { status: number; body: string }[]>): { url: string; method: string }[] {
  const calls: { url: string; method: string }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    const key = `${init.method ?? "GET"} ${url}`;
    calls.push({ url, method: init.method ?? "GET" });
    const next = map[key]?.shift();
    if (!next) throw new Error(`no answer queued for ${key}`);
    return new Response(next.body, { status: next.status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return calls;
}

test("the checks are read from /doctor, and run again with retest=1", async () => {
  const calls = route({ "GET /api/v2/doctor": [{ status: 200, body: JSON.stringify(doctorBody()) }], "GET /api/v2/doctor?retest=1": [{ status: 200, body: JSON.stringify(doctorBody()) }] });
  assert.deepEqual(await getDoctor(), doctorBody());
  assert.equal(calls[0].url, "/api/v2/doctor");
  assert.deepEqual(await getDoctor(true), doctorBody());
  assert.equal(calls[1].url, "/api/v2/doctor?retest=1");
});

test("the encoder fix waits for its run on the worker, then answers the checks again", async () => {
  const calls = route({
    "POST /api/v2/workers/local/capabilities/test": [{ status: 200, body: '{"runId":"r1"}' }],
    "GET /api/v2/workers/local": [{ status: 200, body: '{"id":"local","test":{"runId":"r1","running":false,"finishedAt":"2026-11-28T07:30:00Z"}}' }],
    "GET /api/v2/doctor?retest=1": [{ status: 200, body: JSON.stringify(doctorBody()) }],
  });
  assert.deepEqual(await runHealthFix("/api/v2/workers/local/capabilities/test"), doctorBody());
  assert.deepEqual(calls.map((c) => `${c.method} ${c.url}`), [
    "POST /api/v2/workers/local/capabilities/test",
    "GET /api/v2/workers/local",
    "GET /api/v2/doctor?retest=1",
  ]);
});

test("a fix the server refuses shows the server's message, and nothing else is read", async () => {
  const calls = route({
    "POST /api/v2/workers/local/capabilities/test": [{ status: 409, body: JSON.stringify({ error: { code: "worker_busy", message: "A worker is starting. Try again in a moment." } }) }],
  });
  await assert.rejects(runHealthFix("/api/v2/workers/local/capabilities/test"), (e: unknown) =>
    e instanceof ApiError && e.code === "worker_busy" && e.message === "A worker is starting. Try again in a moment.");
  assert.equal(calls.length, 1);
});

test("the checks answer 503 starting until the first run; that reads as the starting code", async () => {
  stub(503, JSON.stringify({ error: { code: "starting", message: "Starting up…" } }));
  await assert.rejects(getDoctor(), (e: unknown) => e instanceof ApiError && e.code === "starting" && e.message === "Starting up…");
});

// Settings > Network shares: the list is GET /shares (the golden's body), and a removal is DELETE /shares/{id} (204).
test("the shares list is read from /shares, and has the golden's shape", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/shares.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(golden));
  const out = await getShares();
  assert.equal(calls[0].url, "/api/v2/shares");
  assert.equal(calls[0].init.method, "GET");
  assert.deepEqual(out, golden);
});

test("removing a share sends DELETE to its id and answers nothing", async () => {
  const calls: { url: string; init: RequestInit }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  assert.equal(await deleteShare("1"), null);
  assert.equal(calls[0].url, "/api/v2/shares/1");
  assert.equal(calls[0].init.method, "DELETE");
});

test("a share a library uses is refused with the server's sentence", async () => {
  stub(409, JSON.stringify({ error: { code: "share_in_use", message: "A library uses this share. Remove the library first." } }));
  await assert.rejects(deleteShare("1"), (e: unknown) => e instanceof ApiError && e.code === "share_in_use" && e.message === "A library uses this share. Remove the library first.");
});

// Pause, resume and the all-workers switch: the method, path and body the server reads, and the goldens' bodies back.
test("pausing sends finish as the server reads it ('Finish them' true, 'Stop now' false), and answers the worker", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/worker-pause.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await pauseWorker("local", true), golden);
  assert.equal(calls[0].url, "/api/v2/workers/local/pause");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { finish: true });
  await pauseWorker("local", false);
  assert.deepEqual(JSON.parse(String(calls[1].init.body)), { finish: false });
});

test("resuming a worker posts to its resume path and answers the worker", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/worker-resume.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await resumeWorker("local"), golden);
  assert.equal(calls[0].url, "/api/v2/workers/local/resume");
  assert.equal(calls[0].init.method, "POST");
});

test("the all-workers switch posts to drain and start, and answers the list of workers", async () => {
  const drain = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/workers-drain.json", import.meta.url), "utf8")).body;
  const start = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/workers-start.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(drain));
  assert.deepEqual(await drainAllWorkers(), drain);
  assert.equal(calls[0].url, "/api/v2/workers/all/drain");
  assert.equal(calls[0].init.method, "POST");
  stub(200, JSON.stringify(start));
  assert.deepEqual(await startAllWorkers(), start);
});

// Backups (page 11, #920): each call's method, path and body, and the goldens' shapes; the refusals reach the page as written.
const backupGolden = (name: string) => JSON.parse(readFileSync(new URL(`../../../../internal/api/testdata/contract/${name}`, import.meta.url), "utf8")).body;

test("the backups list is read from /backups and has the golden's shape", async () => {
  const golden = backupGolden("backup-list.json");
  const calls = stub(200, JSON.stringify(golden));
  const out = await getBackups();
  assert.equal(calls[0].url, "/api/v2/backups");
  assert.equal(calls[0].init.method, "GET");
  assert.deepEqual(Object.keys(out).sort(), Object.keys(golden).sort());
  assert.equal(out.keep, golden.keep);
});

test("making a backup posts to /backups and answers the new backup, as the golden does", async () => {
  const golden = backupGolden("backup-made.json");
  const calls = stub(201, JSON.stringify(golden));
  const out = await createBackup();
  assert.equal(calls[0].url, "/api/v2/backups");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(Object.keys(out).sort(), Object.keys(golden).sort());
});

test("deleting a backup sends DELETE to its id and answers nothing", async () => {
  const calls: { url: string; init: RequestInit }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  assert.equal(await deleteBackup("bk-1"), null);
  assert.equal(calls[0].url, "/api/v2/backups/bk-1");
  assert.equal(calls[0].init.method, "DELETE");
});

test("downloading a backup reads its file from /download as the bytes", async () => {
  const calls = stub(200, "database bytes", "application/octet-stream");
  const blob = await downloadBackup("bk-1");
  assert.equal(calls[0].url, "/api/v2/backups/bk-1/download");
  assert.equal(calls[0].init.method, "GET");
  assert.equal(await blob.text(), "database bytes");
});

test("previewing a kept backup posts {backupId} and answers the preview, as the golden does", async () => {
  const golden = backupGolden("backup-preview.json");
  const calls = stub(200, JSON.stringify(golden));
  const out = await previewBackup({ backupId: "bk-1" });
  assert.equal(calls[0].url, "/api/v2/backups/preview");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { backupId: "bk-1" });
  assert.deepEqual(Object.keys(out).sort(), Object.keys(golden).sort());
});

test("previewing a picked file posts it as the multipart part 'file'", async () => {
  const golden = backupGolden("backup-preview.json");
  const calls = stub(200, JSON.stringify(golden));
  const file = new File(["db"], "syp-backup.db");
  await previewBackup({ file });
  assert.equal(calls[0].init.method, "POST");
  const headers = (calls[0].init.headers ?? {}) as Record<string, string>;
  assert.equal(headers["Content-Type"], undefined, "the multipart form sets its own Content-Type, not the JSON one");
  const body = calls[0].init.body as FormData;
  assert.ok(body instanceof FormData);
  assert.equal((body.get("file") as File).name, "syp-backup.db");
});

test("restoring posts {previewId} and answers what the restore did, as the golden does", async () => {
  const golden = backupGolden("backup-restored.json");
  const calls = stub(200, JSON.stringify(golden));
  const out = await applyBackup("pv-1");
  assert.equal(calls[0].url, "/api/v2/backups/apply");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { previewId: "pv-1" });
  assert.deepEqual(out.keptNotInBackup, golden.keptNotInBackup);
});

// Each refusal the server sends: its code and its sentence, as it is written.
const backupRefusals: [string, () => Promise<unknown>, number, string, string][] = [
  ["not_enough_space", () => createBackup(), 507, "not_enough_space", "There isn't room for the backup. Nothing was changed."],
  ["jobs_running", () => applyBackup("pv-1"), 409, "jobs_running", "Wait for the running jobs to finish, then restore."],
  ["preview_expired", () => applyBackup("pv-1"), 404, "preview_expired", "That preview has expired. Preview the backup again."],
  ["not_a_backup", () => previewBackup({ backupId: "bk-1" }), 400, "not_a_backup", "That file is not a backup of this app."],
  ["backup_too_new", () => previewBackup({ backupId: "bk-1" }), 409, "backup_too_new", "That backup is from a newer version of the app. Update the app first."],
  ["too_large", () => previewBackup({ file: new File(["x"], "big.db") }), 413, "too_large", "That file is too large to be a backup."],
  ["backup_not_found", () => downloadBackup("gone"), 404, "backup_not_found", "That backup doesn't exist."],
];
for (const [name, call, status, code, message] of backupRefusals) {
  test(`a backup refusal (${name}) shows the server's sentence`, async () => {
    stub(status, JSON.stringify({ error: { code, message } }));
    await assert.rejects(call(), (e: unknown) => e instanceof ApiError && e.code === code && e.message === message, name);
  });
}


// The server's answers for a restore that conflicts or fails (backups_restore.go), shown as they are written.
test("a restore that conflicts shows the server's sentence", async () => {
  stub(409, JSON.stringify({ error: { code: "restore_conflict", message: "A library in the backup uses a folder that another library already has. Nothing was restored." } }));
  await assert.rejects(applyBackup("pv-1"), (e: unknown) => e instanceof ApiError && e.code === "restore_conflict" && e.message.startsWith("A library in the backup uses a folder"));
});

test("a restore that fails shows the server's sentence, with the safety backup's id", async () => {
  stub(500, JSON.stringify({ error: { code: "restore_failed", message: "The restore failed and nothing was changed. The backup made just before it is bk-safe." } }));
  await assert.rejects(applyBackup("pv-1"), (e: unknown) => e instanceof ApiError && e.code === "restore_failed" && e.message.endsWith("bk-safe."));
});

// requestForm on a 200 whose body is not JSON does not throw (the parse guard); removing the guard fails this.
test("previewing a file whose 200 answer is not JSON does not throw", async () => {
  stub(200, "not json at all", "text/plain");
  const out = await previewBackup({ file: new File(["db"], "x.db") });
  assert.equal(out, null);
});

// A body that breaks off mid-read is unreachable, as request and requestForm map it.
test("a download whose body breaks off mid-read is unreachable", async () => {
  globalThis.fetch = (async () => {
    const body = new ReadableStream({ start(c) { c.error(new Error("connection reset")); } });
    return new Response(body, { status: 200 });
  }) as typeof fetch;
  await assert.rejects(downloadBackup("bk-1"), (e: unknown) => e instanceof ApiError && e.code === "unreachable" && e.message === "Can't reach the server.");
});
// Workflow export and import (workshop #962): the published revision as a file, and a file made into a new draft.
test("exporting a workflow reads its file from /export, and has the golden's shape", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/workflow-export.json", import.meta.url), "utf8")).body;
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await exportWorkflow("2"), golden);
  assert.equal(calls[0].url, "/api/v2/workflows/2/export");
  assert.equal(calls[0].init.method, "GET");
});

test("exporting an unpublished workflow is refused with the server's sentence", async () => {
  stub(409, JSON.stringify({ error: { code: "not_published", message: "Publish this workflow before exporting it." } }));
  await assert.rejects(exportWorkflow("2"), (e: unknown) => e instanceof ApiError && e.code === "not_published" && e.message === "Publish this workflow before exporting it.");
});

test("importing sends the file's own text as the body, and answers the new workflow's id and problems", async () => {
  const golden = JSON.parse(readFileSync(new URL("../../../../internal/api/testdata/contract/workflow-import.json", import.meta.url), "utf8")).body;
  const calls = stub(201, JSON.stringify(golden));
  const file = '{"format":"syp-workflow","formatVersion":1}';
  assert.deepEqual(await importWorkflow(file), golden);
  assert.equal(calls[0].url, "/api/v2/workflows/import");
  assert.equal(calls[0].init.method, "POST");
  assert.equal(String(calls[0].init.body), file, "the file's bytes, not a re-encoding");
});

test("an import the server refuses shows its sentence: the old app's file, another format version, a flow that is not three steps", async () => {
  stub(400, JSON.stringify({ error: { code: "not_a_workflow", message: "This file is from the old app. Make the workflow again here." } }));
  await assert.rejects(importWorkflow("{}"), (e: unknown) => e instanceof ApiError && e.code === "not_a_workflow" && e.message === "This file is from the old app. Make the workflow again here.");
  stub(400, JSON.stringify({ error: { code: "not_a_workflow", message: "This file is in format version 2. This version of syp opens format version 1." } }));
  await assert.rejects(importWorkflow("{}"), (e: unknown) => e instanceof ApiError && e.code === "not_a_workflow" && e.message.includes("format version 2"));
  stub(400, JSON.stringify({ error: { code: "invalid_flow", message: "A workflow has exactly three steps: Video, Audio and Save." } }));
  await assert.rejects(importWorkflow("{}"), (e: unknown) => e instanceof ApiError && e.code === "invalid_flow");
});

// Notifications (page 11, #971): each call's method, path and body, and the goldens' shapes.
const notifyGolden = (name: string) => JSON.parse(readFileSync(new URL(`../../../../internal/api/testdata/contract/${name}`, import.meta.url), "utf8")).body;

test("the notifications document is read from /notifications and has the golden's shape", async () => {
  const golden = notifyGolden("notifications.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await getNotifications(), golden);
  assert.equal(calls[0].url, "/api/v2/notifications");
  assert.equal(calls[0].init.method, "GET");
});

test("the events a target can send are read from /notifications/events, as the golden lists them", async () => {
  const golden = notifyGolden("notifications-events.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await getNotifyEvents(), golden);
  assert.equal(calls[0].url, "/api/v2/notifications/events");
});

test("saving the document sends PATCH /notifications with only the changed fields, and answers the document", async () => {
  const golden = notifyGolden("notifications-patch.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await patchNotifications({ summary: { mode: "daily", at: "08:00" } }), golden);
  assert.equal(calls[0].url, "/api/v2/notifications");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { summary: { mode: "daily", at: "08:00" } });
});

test("a link base the server refuses shows its sentence on its field", async () => {
  stub(400, JSON.stringify({ error: { code: "invalid_url", message: "Start the address with http:// or https://.", field: "linkBase" } }));
  await assert.rejects(patchNotifications({ linkBase: "nas:8484" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_url" && e.field === "linkBase" && e.message === "Start the address with http:// or https://.");
});

test("creating a target posts to /notifications/targets and answers the target, as the golden does", async () => {
  const golden = notifyGolden("notification-target.json");
  const calls = stub(201, JSON.stringify(golden));
  const input = { name: "Discord", kind: "discord" as const, url: "https://discord.com/api/webhooks/1", enabled: true, events: ["job.failed", "health.failed"] };
  assert.deepEqual(await createTarget(input), golden);
  assert.equal(calls[0].url, "/api/v2/notifications/targets");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), input);
});

test("changing a target patches /notifications/targets/{id} with only what changed", async () => {
  const golden = notifyGolden("notification-target.json");
  const calls = stub(200, JSON.stringify(golden));
  await patchTarget("target-1", { enabled: false });
  assert.equal(calls[0].url, "/api/v2/notifications/targets/target-1");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { enabled: false });
});

test("removing a target sends DELETE to its id and answers nothing", async () => {
  const calls: { url: string; init: RequestInit }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  assert.equal(await deleteTarget("target-1"), null);
  assert.equal(calls[0].url, "/api/v2/notifications/targets/target-1");
  assert.equal(calls[0].init.method, "DELETE");
});

test("a test message posts the target's id and answers what the server sent, as the golden does", async () => {
  const golden = notifyGolden("notification-test.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await testTarget({ id: "target-1" }), golden);
  assert.equal(calls[0].url, "/api/v2/notifications/test");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { id: "target-1" });
});

// Connections (page 11, #986): each call's method, path and body, the goldens' shapes, and a refusal shown as written.
test("the integrations list is read from /integrations and has the golden's shape", async () => {
  const golden = notifyGolden("integrations.json");
  const calls = stub(200, JSON.stringify(golden));
  assert.deepEqual(await getIntegrations(), golden);
  assert.equal(calls[0].url, "/api/v2/integrations");
  assert.equal(calls[0].init.method, "GET");
});

test("adding an integration posts to /integrations and answers it", async () => {
  const calls = stub(201, JSON.stringify(notifyGolden("integrations.json")[0]));
  const input = { kind: "sonarr" as const, name: "Sonarr", url: "http://sonarr:8989", apiKey: "k", pathMappings: [{ theirPath: "/tv", ourPath: "/mnt/tv" }], enabled: true };
  await createIntegration(input);
  assert.equal(calls[0].url, "/api/v2/integrations");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), input);
});

test("editing an integration patches /integrations/{id} with only what changed", async () => {
  const calls = stub(200, JSON.stringify(notifyGolden("integrations.json")[0]));
  await patchIntegration("int-1", { name: "Sonarr (TV)" });
  assert.equal(calls[0].url, "/api/v2/integrations/int-1");
  assert.equal(calls[0].init.method, "PATCH");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), { name: "Sonarr (TV)" });
});

test("removing an integration sends DELETE to its id and answers nothing", async () => {
  const calls: { url: string; init: RequestInit }[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  assert.equal(await deleteIntegration("int-1"), null);
  assert.equal(calls[0].url, "/api/v2/integrations/int-1");
  assert.equal(calls[0].init.method, "DELETE");
});

test("testing an integration posts its input to /integrations/test and answers what the server found, as the golden does", async () => {
  const golden = notifyGolden("integrations-test.json");
  const calls = stub(200, JSON.stringify(golden));
  const input = { kind: "sonarr" as const, url: "http://sonarr:8989", apiKey: "k" };
  assert.deepEqual(await testIntegration(input), golden);
  assert.equal(calls[0].url, "/api/v2/integrations/test");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(String(calls[0].init.body)), input);
});

test("an integration address the server refuses shows its sentence on its field", async () => {
  stub(400, JSON.stringify({ error: { code: "invalid_url", message: "Start the address with http:// or https://.", field: "url" } }));
  await assert.rejects(createIntegration({ kind: "sonarr", url: "sonarr:8989" }), (e: unknown) =>
    e instanceof ApiError && e.code === "invalid_url" && e.field === "url" && e.message === "Start the address with http:// or https://.");
});


// The mock's integration sentences are the server's (internal/notify/integrations.go), so the page reads the same words on either build.
test("the mock's integration refusals say what the server says", () => {
  const mock = readFileSync(new URL("../mockSettings.ts", import.meta.url), "utf8");
  assert.match(mock, /"Use an address that starts with http:\/\/ or https:\/\/ and names a host\."/);
  // Notification targets say "Start the address" (internal/notify/notify.go:302), integrations say "Use an address" (integrations.go:109).
  // A function's body is the text up to the next "export function", so each sentence is checked in its own function.
  const fn = (name: string) => (mock.split(`export function ${name}`)[1] ?? "").split("export function")[0];
  assert.match(fn("createTarget"), /"Start the address with http:\/\/ or https:\/\/\."/);
  assert.match(fn("testTarget"), /"Start the address with http:\/\/ or https:\/\/\."/);
  assert.match(mock, /"Enter the app's key\."/);
  assert.match(mock, /"Each mapping needs an absolute folder on both sides\."/);
});
