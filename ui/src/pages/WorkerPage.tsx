import { useEffect, useRef, useState } from "react";
import { Link, navigate, useLocation } from "../router.tsx";
import { clock } from "../format/time.ts";
import { api, ApiError, onSummaryChanged, type Job, type WorkerDetail, type WorkerEncoder, type WorkerLibrary } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { JobRow } from "./Jobs.tsx";
import { disablesEncoderTest, lateTestMessage, testFinished, waitUntil } from "./encoderTest.ts";
import { PauseDialog, RemoveDialog, StatePill, errorText } from "./workerParts.tsx";
import { codecLabel, countedTotal, formEncoders, statusWords } from "../format/encoders.ts";
import { holdingBackLine } from "../format/holdingBack.ts";
import { olderBuildLine } from "../format/workerBuild.ts";
import { workerUpdateLine } from "../format/workerUpdate.ts";
import { SEND_FILES_LINE } from "../format/noLibrary.ts";
import { workerWhere } from "../format/workerWhere.ts";

// One worker's page (pages/10-workers.md, the worker panel). Changed fields only go to the server on Save.

// Hours are "HH:MM" unless anyTime. The encoders are in preference order: the first is tried first.
type EncoderSlots = { family: WorkerEncoder["family"]; slots: number };
type Settings = { anyTime: boolean; from: string; to: string; encoders: EncoderSlots[] };
type Lib = { ticked: boolean; workerPath: string; mode: WorkerLibrary["mode"] };

const TEST_TEXT: Record<WorkerLibrary["test"]["state"], string> = {
  untested: "Not tested",
  pending: "Testing…",
  ok: "Works",
  failed: "Failed",
};

const hoursOf = (s: Settings) => (s.anyTime ? null : { from: s.from, to: s.to });

const settingsOf = (w: WorkerDetail): Settings => ({
  anyTime: w.hours === null,
  from: w.hours?.from ?? "09:00",
  to: w.hours?.to ?? "17:00",
  encoders: formEncoders(w.encoders),
});

// The worker's own settings: a refusal of one of these is shown under its field.
const SETTING_FIELDS = ["hours"];

export function WorkerPage({ id }: { id: string }) {
  const { query } = useLocation();
  const worker = useApi(() => api.getWorker(id), [id], ["worker"]);
  const libs = useApi(() => api.getLibraries(), [], ["libraries"]);
  const jobs = useApi(() => api.getJobs({ worker: id }), [id], ["jobs"]);
  // The all-workers switch changes pausedGlobally here, so the page reads the worker again when it changes.
  useEffect(() => onSummaryChanged(worker.reload), [worker.reload]);
  const [saved, setSaved] = useState<Settings | null>(null);
  // Set when this machine has no encoder detector (encoder_test_unavailable): the test stays off until the page reloads.
  const [encodersOff, setEncodersOff] = useState(false);
  const [form, setForm] = useState<Settings | null>(null);
  const [libForm, setLibForm] = useState<Record<string, Lib>>({});
  const [libSaved, setLibSaved] = useState<Record<string, Lib>>({});
  const [tests, setTests] = useState<Record<string, WorkerLibrary["test"]>>({});
  const [dialog, setDialog] = useState<"pause" | "remove" | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  // A refusal of one of the worker's own settings shows under that field, as Settings does; anything else stays in err.
  const [fieldErr, setFieldErr] = useState<{ field: string; message: string } | null>(null);
  // A refusal of the encoder list names its row (encoders[i].field, i in the list that was sent); anything else is the section's.
  const [encProblem, setEncProblem] = useState<{ field: string; message: string } | null>(null);
  const [encSent, setEncSent] = useState<EncoderSlots[]>([]);
  // A refusal of the libraries save names its row (libraries[i].field, i the ticked row in list order); it shows under that row.
  const [libProblem, setLibProblem] = useState<{ field: string; message: string } | null>(null);
  // The list the last libraries save sent: a refusal's libraries[i] is row i of this list, whatever the form says now.
  const [libSent, setLibSent] = useState<{ libraryId: string }[]>([]);
  const [msg, setMsg] = useState<string | null>(null);
  // The run an encoder test stopped waiting for after 30 s: when the worker is read again (worker.changed when it goes
  // offline, worker.encoders when its list changed) and the run has finished, the "still running" sentence is replaced
  // (live check de038408, a worker that went offline mid-test).
  const [lateRun, setLateRun] = useState<string | null>(null);
  // Which Save was just done, so "Saved." shows beside that Save button.
  const [savedWhere, setSavedWhere] = useState<"settings" | "libs" | null>(null);

  const w = worker.data;
  useEffect(() => {
    if (!lateRun) return;
    const late = lateTestMessage(w, lateRun);
    if (late) {
      setMsg(late);
      setLateRun(null);
    }
  }, [w, lateRun]);

  const settingsDirty = !!form && !!saved && JSON.stringify(form) !== JSON.stringify(saved);
  const libsDirty = JSON.stringify(libForm) !== JSON.stringify(libSaved);
  // A refresh reads the worker again (the all-workers switch, a save elsewhere). A form with edits in progress keeps
  // its values through that refresh; only the state fields and the tests update.
  const dirty = useRef({ settings: false, libs: false });
  dirty.current = { settings: settingsDirty, libs: libsDirty };

  useEffect(() => {
    if (!w) return;
    if (!dirty.current.settings) {
      const s = settingsOf(w);
      setSaved(s);
      setForm(s);
    }
    if (!dirty.current.libs) {
      const byLib: Record<string, Lib> = {};
      for (const l of libs.data ?? []) {
        const have = w.libraries.find((x) => x.libraryId === l.id);
        byLib[l.id] = { ticked: !!have, workerPath: have?.workerPath ?? "", mode: have?.mode ?? "read_write" };
      }
      setLibSaved(byLib);
      setLibForm(byLib);
    }
    setTests(Object.fromEntries(w.libraries.map((x) => [x.libraryId, x.test])));
  }, [w, libs.data]);

  // "Add a library" (Workers) and the join prompt land here: the libraries section is in view.
  const wantsLibraries = query.get("libraries") === "1";
  // Once per arrival, after the cards above it have loaded (on a phone the jobs list arriving later pushed the card
  // below the fold). w is a new object on every reload and the query stays in the URL, so scrolledFor keeps it to one.
  const wId = w?.id;
  const scrolledFor = useRef<string | null>(null);
  // Loaded or failed: a jobs list that can't load must not stop the scroll.
  const pageReady = !!wId && !libs.loading && !jobs.loading;
  useEffect(() => {
    if (!wantsLibraries || !pageReady || scrolledFor.current === wId) return;
    scrolledFor.current = wId!;
    document.getElementById("w-libraries")?.scrollIntoView();
  }, [wId, wantsLibraries, pageReady]);

  const run = async (fn: () => Promise<unknown>, after?: () => void) => {
    setBusy(true);
    setErr(null);
    setFieldErr(null);
    setEncProblem(null);
    setLibProblem(null);
    setMsg(null);
    setLateRun(null);
    setSavedWhere(null);
    try {
      await fn();
      after?.();
    } catch (e) {
      if (e instanceof ApiError && e.field && SETTING_FIELDS.includes(e.field)) setFieldErr({ field: e.field, message: e.message });
      else if (e instanceof ApiError && e.field?.startsWith("libraries[")) setLibProblem({ field: e.field, message: e.message });
      else if (e instanceof ApiError && e.field && (e.field === "encoders" || e.field.startsWith("encoders["))) setEncProblem({ field: e.field, message: e.message });
      else setErr(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  const reloadAll = () => {
    worker.reload();
    jobs.reload();
  };

  const saveSettings = () => {
    if (!form || !saved) return;
    const sent = form;
    const patch: Parameters<typeof api.patchWorker>[1] = {};
    if (JSON.stringify(hoursOf(form)) !== JSON.stringify(hoursOf(saved))) patch.hours = hoursOf(form);
    // The whole list goes, in the new order, so the server gets one order and one set of slots.
    if (JSON.stringify(form.encoders) !== JSON.stringify(saved.encoders)) patch.encoders = form.encoders;
    if (Object.keys(patch).length === 0) return;
    setEncSent(form.encoders);
    run(() => api.patchWorker(id, patch), () => {
      // The saved copy is what was sent, so the form stops reading as dirty.
      setSaved(sent);
      setSavedWhere("settings");
      worker.reload();
    });
  };

  // Moves one family up or down the list. The buttons are the keyboard and screen-reader way; nothing needs a drag.
  const moveEncoder = (i: number, by: number) => {
    if (!form) return;
    const j = i + by;
    if (j < 0 || j >= form.encoders.length) return;
    const list = [...form.encoders];
    [list[i], list[j]] = [list[j], list[i]];
    setForm({ ...form, encoders: list });
  };

  const setSlots = (i: number, slots: number) => {
    if (!form) return;
    setForm({ ...form, encoders: form.encoders.map((e, k) => (k === i ? { ...e, slots } : e)) });
  };

  const tickedList = () =>
    Object.entries(libForm)
      .filter(([, l]) => l.ticked)
      .map(([libraryId, l]) => ({ libraryId, workerPath: l.workerPath.trim(), mode: l.mode }));
  const saveLibs = () => {
    const sent = libForm;
    const list = tickedList();
    setLibSent(list);
    run(() => api.patchWorker(id, { libraries: list }), () => {
      setLibSaved(sent);
      setSavedWhere("libs");
      worker.reload();
    });
  };

  // Each library's test has its own stop. Leaving the page stops every wait, so no answer lands on an unmounted page.
  const stops = useRef<Record<string, AbortController>>({});
  useEffect(() => () => Object.values(stops.current).forEach((c) => c.abort()), []);
  const testPath = (libraryId: string) => {
    stops.current[libraryId]?.abort();
    const stop = new AbortController();
    stops.current[libraryId] = stop;
    setTests((t) => ({ ...t, [libraryId]: { state: "pending" } }));
    api
      .testWorkerPath(id, libraryId)
      .then(() => api.waitForPathTest(id, libraryId, stop.signal))
      .then((res) => {
        if (!stop.signal.aborted) setTests((t) => ({ ...t, [libraryId]: res }));
      })
      .catch((e: unknown) => {
        if (!stop.signal.aborted) setTests((t) => ({ ...t, [libraryId]: { state: "failed", message: errorText(e) } }));
      });
  };

  // The test answers a run id; the page reads the worker until that run has finished (its result is then on the worker).
  const testEncoders = () =>
    run(async () => {
      let runId: string;
      try {
        ({ runId } = await api.testEncoders(id));
      } catch (e) {
        // The server's sentence still shows (run's catch); this machine can't test, so the button stays off until reload.
        if (e instanceof ApiError && disablesEncoderTest(e.code)) setEncodersOff(true);
        throw e;
      }
      setMsg("Testing the encoders…");
      const finished = await waitUntil(async () => testFinished(await api.getWorker(id), runId), {
        tries: 30,
        delayMs: 1000,
        sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
      });
      setMsg(finished ? "Test finished. The encoder list is updated." : "The test is still running. Refresh in a moment to see the result.");
      if (!finished) setLateRun(runId);
      worker.reload();
    });

  if (!w) {
    return (
      <>
        <p className="muted">
          <Link to="/workers">← Workers</Link>
        </p>
        {worker.error && !worker.loading ? (
          <p className="bad">
            Can't load this worker.{" "}
            <button type="button" className="btn ghost sm" onClick={worker.reload}>Try now</button>
          </p>
        ) : (
          <span className="skel" style={{ height: 120 }} />
        )}
      </>
    );
  }

  const offline = w.state === "offline";
  // The row an encoder refusal belongs to: its encoders[i] is the i-th entry of the list that was sent.
  const encIdx = encProblem ? /^encoders\[(\d+)\]/.exec(encProblem.field) : null;
  const encProblemFamily = encIdx ? encSent[Number(encIdx[1])]?.family : undefined;

  // The row a libraries refusal belongs to: its libraries[i] is the i-th entry of the list that was sent.
  const problemIdx = libProblem ? /^libraries\[(\d+)\]\./.exec(libProblem.field) : null;
  const libProblemId = problemIdx ? libSent[Number(problemIdx[1])]?.libraryId : undefined;

  return (
    <>
      <p className="muted sm" style={{ margin: "0 0 8px" }}>
        <Link to="/workers">← Workers</Link>
      </p>
      <div className="pagehead">
        <div style={{ minWidth: 0 }}>
          <h1>{w.name}</h1>
          {!w.local && <div className="muted sm">{workerWhere(w)}</div>}
        </div>
        <span className="sp"></span>
        <StatePill w={w} />
        {holdingBackLine(w.holdingBack) && <span className="muted sm">{holdingBackLine(w.holdingBack)}</span>}
        {olderBuildLine(w) && <span className="muted sm">{olderBuildLine(w)}</span>}
        {workerUpdateLine(w) && <span className="muted sm">{workerUpdateLine(w)}</span>}
        {!offline && !w.paused && (
          <button
            type="button"
            className={`btn sm${w.pausedGlobally ? " dis" : ""}`}
            onClick={() => setDialog("pause")}
            disabled={busy || w.pausedGlobally}
            title={w.pausedGlobally ? "Paused for all workers" : undefined}
          >
            Pause
          </button>
        )}
        {w.paused && (
          <button
            type="button"
            className={`btn sm${w.pausedGlobally ? " dis" : ""}`}
            onClick={() => run(() => api.resumeWorker(id), reloadAll)}
            disabled={busy || w.pausedGlobally}
            title={w.pausedGlobally ? "Paused for all workers" : undefined}
          >
            Resume
          </button>
        )}
        {!w.local && (
          <button type="button" className="btn bad sm" onClick={() => setDialog("remove")} disabled={busy}>Remove</button>
        )}
      </div>

      {offline && (
        <div className="note">
          <span>
            {w.name} is offline{w.since ? ` since ${clock(w.since)}` : ""}. Its jobs moved back to the queue.
          </span>
        </div>
      )}
      {err && <p className="err" role="alert">{err}</p>}
      {msg && <p className="muted sm" role="status">{msg}</p>}

      {form && (
        <section className="card">
          <h2 className="h3">Settings</h2>
          {w.local && (
            <div className="field">
              <span className="lbl">Files at once</span>
              <span className="tnum" role="status">{countedTotal(form.encoders, w.encoders)}</span>
              <div className="hint">The total of the encoders that passed their test.</div>
            </div>
          )}
          <div className="field">
            <label className="lbl" htmlFor="w-anytime">Hours it may work</label>
            <label className="row" style={{ gap: 8 }}>
              <input
                id="w-anytime"
                type="checkbox"
                checked={form.anyTime}
                onChange={(e) => setForm({ ...form, anyTime: e.target.checked })}
              />
              Any time
            </label>
            {!form.anyTime && (
              <>
                <div className="row" style={{ marginTop: 8 }}>
                  <input
                    aria-label="From"
                    className="inp"
                    type="time"
                    value={form.from}
                    onChange={(e) => setForm({ ...form, from: e.target.value })}
                  />
                  <span className="muted">to</span>
                  <input
                    aria-label="To"
                    className="inp"
                    type="time"
                    value={form.to}
                    onChange={(e) => setForm({ ...form, to: e.target.value })}
                  />
                </div>
                <div className="hint">From later than To runs overnight, such as 22:00 to 06:00.</div>
              </>
            )}
            {fieldErr?.field === "hours" && <p className="bad" role="alert">{fieldErr.message}</p>}
          </div>
          <div className="field">
            <span className="lbl" id="w-enc-title">Encoders</span>
            {form.encoders.length === 0 ? (
              <p className="muted">Waiting for this worker to report its encoders.</p>
            ) : (
              <>
                {!w.local && <p className="muted sm">This worker converts one file at a time. The order sets which encoder it tries first.</p>}
                <div role="group" aria-labelledby="w-enc-title">
                  {form.encoders.map((row, i) => {
                    const enc = w.encoders.find((e) => e.family === row.family);
                    if (!enc) return null;
                    const st = statusWords(enc.status);
                    const failing = enc.status === "failing";
                    const rowMsg = encProblemFamily === row.family ? encProblem?.message : null;
                    return (
                      <div key={row.family} className="row" style={{ flexWrap: "wrap", gap: 8, padding: "8px 0", borderTop: i ? "1px solid var(--line, #e5e5e5)" : undefined }}>
                        <div style={{ minWidth: 0, flex: "1 1 220px" }}>
                          <b>{enc.label}</b>
                          {enc.device && <span className="mono sm"> {enc.device}</span>}
                          <div className="sm">
                            <span className={failing ? "bad" : enc.status === "ok" ? "ok" : "muted"}>
                              <span aria-hidden="true">{st.icon}</span> {st.text}
                            </span>
                          </div>
                          {enc.status === "untested" && row.slots > 0 && (
                            <div className="hint xs">Not tested yet: it gets no files until a test passes.</div>
                          )}
                          {enc.codecs.length > 0 && (
                            <div className="hint xs">{enc.codecs.map((c) => `${codecLabel(c.name)} ${c.ok ? "✓" : "✗"}`).join(" · ")}</div>
                          )}
                        </div>
                        <label className="row" style={{ gap: 6 }}>
                          <span className="muted sm">Files at once</span>
                          <input
                            className="inp narrow"
                            type="number"
                            min={0}
                            max={16}
                            aria-label={`Files at once on ${enc.label}`}
                            value={row.slots}
                            disabled={failing}
                            onChange={(e) => setSlots(i, Number(e.target.value))}
                          />
                        </label>
                        {failing && enc.reason && <span className="bad sm" style={{ flex: "1 1 100%" }}>{enc.reason}</span>}
                        <div className="row" style={{ gap: 6 }}>
                          <button type="button" className="btn sm" onClick={() => moveEncoder(i, -1)} disabled={busy || i === 0} aria-label={`Move ${enc.label} up`}>Move up</button>
                          <button type="button" className="btn sm" onClick={() => moveEncoder(i, 1)} disabled={busy || i === form.encoders.length - 1} aria-label={`Move ${enc.label} down`}>Move down</button>
                        </div>
                        {rowMsg && <p className="bad xs" role="alert" style={{ flex: "1 1 100%", margin: 0 }}>{rowMsg}</p>}
                      </div>
                    );
                  })}
                </div>
              </>
            )}
            {encProblem && !encProblemFamily && <p className="bad" role="alert">{encProblem.message}</p>}
            <div className="row">
              <button type="button" className="btn sm" onClick={testEncoders} disabled={busy || encodersOff}>Test the encoders</button>
            </div>
          </div>
          <div className="row" style={{ justifyContent: "flex-end" }}>
            {savedWhere === "settings" && <span className="muted sm" role="status">Saved.</span>}
            <button type="button" className="btn primary sm" onClick={saveSettings} disabled={!settingsDirty || busy}>Save</button>
          </div>
        </section>
      )}

      {!w.local && (
        <section className="card" id="w-libraries">
          <h2 className="h3">Libraries</h2>
          {(libs.data ?? []).length === 0 && <p className="muted">No libraries yet. Add one on Libraries, then tick it here.</p>}
          {(libs.data ?? []).map((l) => {
            const row = libForm[l.id];
            if (!row) return null;
            const t = tests[l.id] ?? { state: "untested" as const };

            // Test checks the saved path (page 10), so it waits until the field matches what is saved.
            const savedPath = w.libraries.find((x) => x.libraryId === l.id)?.workerPath ?? "";
            const unsaved = row.workerPath.trim() !== savedPath.trim();
            const failed = row.ticked && t.state === "failed" && t.message;
            // An untested row can carry the server's reason (e.g. no folder is set, so its files go by transfer): neutral, not red.
            const waitingForSave = row.ticked && unsaved && !!row.workerPath.trim();
            // Once a path is typed but not saved, "Save to test this path" replaces the old reason (it no longer holds).
            const untestedNote = row.ticked && t.state === "untested" && t.message && !waitingForSave;
            // A ticked library with no folder goes by transfer: the default for a worker that has no share to read.
            // Only when the server gave no reason of its own: its no-folder sentence already says files go by transfer.
            const sendFiles = row.ticked && !row.workerPath.trim() && !untestedNote;
            return (
              <div className="librow" key={l.id}>
                <label className="librow-name">
                  <input
                    type="checkbox"
                    checked={row.ticked}
                    onChange={(e) => {
                      setLibForm({ ...libForm, [l.id]: { ...row, ticked: e.target.checked } });
                      if (libProblemId === l.id) setLibProblem(null);
                    }}
                  />{" "}
                  <b>{l.name}</b>
                  <span className="librow-path muted xs mono">{l.path}</span>
                </label>
                <div className="librow-field">
                  <input
                    aria-label={`Path on ${w.name} for ${l.name}`}
                    className="inp mono"
                    placeholder="Path on this worker"
                    value={row.workerPath}
                    disabled={!row.ticked}
                    onChange={(e) => {
                      setLibForm({ ...libForm, [l.id]: { ...row, workerPath: e.target.value } });
                      // Editing the row answers its refusal: the sentence goes, so the person can save again.
                      if (libProblemId === l.id) setLibProblem(null);
                    }}
                  />
                </div>
                <div className="librow-act">
                  <button
                    type="button"
                    className="btn sm"
                    onClick={() => testPath(l.id)}
                    disabled={!row.ticked || !row.workerPath.trim() || unsaved || t.state === "pending"}
                  >
                    Test
                  </button>
                  {row.ticked && (
                    <span className={`pill ${t.state === "ok" ? "ok" : t.state === "failed" ? "bad" : t.state === "pending" ? "run" : ""}`}>
                      {TEST_TEXT[t.state]}
                    </span>
                  )}
                </div>
                {(failed || untestedNote || waitingForSave || sendFiles) && (
                  <div className="librow-msg xs">
                    {failed && <span className="bad">{t.message}</span>}
                    {untestedNote && <span className="muted">{t.message}</span>}
                    {waitingForSave && <span className="muted">Save to test this path</span>}
                    {sendFiles && <span className="muted">Send files: {SEND_FILES_LINE}</span>}
                  </div>
                )}
                {libProblem && libProblemId === l.id && (
                  <div className="librow-msg xs">
                    <span className="bad">{libProblem.message}</span>
                  </div>
                )}
              </div>
            );
          })}
          {w.newLibraries.length > 0 && (
            <p className="muted sm">New: {w.newLibraries.map((l) => l.name).join(", ")}, not taken yet.</p>
          )}
          <div className="row" style={{ justifyContent: "flex-end" }}>
            {savedWhere === "libs" && <span className="muted sm" role="status">Saved.</span>}
            <button type="button" className="btn primary sm" onClick={saveLibs} disabled={!libsDirty || busy}>Save</button>
          </div>
        </section>
      )}
      {w.local && <p className="muted">Takes every library, at the same paths.</p>}

      <section className="card" style={{ padding: 0 }}>
        <div className="row" style={{ padding: "12px 14px" }}>
          <h2 className="h3" style={{ margin: 0 }}>Recent jobs</h2>
          <span className="sp"></span>
          <Link to={`/settings/log?worker=${id}`}>System log</Link>
        </div>
        {jobs.error && !jobs.data && <p className="bad pad">Can't load this worker's jobs.</p>}
        {jobs.data && jobs.data.items.length === 0 && <p className="muted pad">No jobs yet.</p>}
        {jobs.data && jobs.data.items.length > 0 && (
          <table className="tbl wk-jobs">
            <thead>
              <tr>
                <th>Status</th>
                <th>File</th>
                <th>Step</th>
                <th className="num">Progress</th>
                <th className="num">When</th>
                <th className="num">Result</th>
              </tr>
            </thead>
            <tbody>
              {jobs.data.items.slice(0, 10).map((j: Job) => (
                <JobRow key={j.id} j={j} filter="" />
              ))}
            </tbody>
          </table>
        )}
      </section>

      {dialog === "pause" && (
        <PauseDialog w={w} onClose={() => setDialog(null)} onDone={() => { setDialog(null); reloadAll(); }} />
      )}
      {dialog === "remove" && (
        <RemoveDialog w={w} onClose={() => setDialog(null)} onDone={() => navigate("/workers")} />
      )}
    </>
  );
}
