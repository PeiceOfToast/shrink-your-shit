import { useEffect, useState } from "react";
import { navigate, useLocation } from "../router.tsx";
import { api, formatCount, onSummaryChanged, type Worker } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { AddWorker } from "./AddWorker.tsx";
import { WaitingToJoin } from "./WaitingToJoin.tsx";
import { RemoveDialog, StatePill } from "./workerParts.tsx";
import { encoderSummary, filesAtOnce } from "../format/encoders.ts";
import { holdingBackLine } from "../format/holdingBack.ts";
import { olderBuildLine } from "../format/workerBuild.ts";
import { libraryHold, libraryPageHref } from "../format/noLibrary.ts";
import { workerWhere } from "../format/workerWhere.ts";
import { nowColumn, phoneNowText } from "../format/workerNow.ts";
import { freeAbout } from "../format/time.ts";
import { workerUpdateLine } from "../format/workerUpdate.ts";

// Built from pages/10-workers.md. A row click opens the worker's page; ?add=1 opens Add worker.
// On a phone (see .wkr in app.css) each worker is two lines: name and state, then address · encoders · Now.

function WorkerRow({ w, onRemove }: { w: Worker; onRemove: (w: Worker) => void }) {
  const open = () => navigate(`/workers/${w.id}`);
  const where = workerWhere(w);
  const hold = holdingBackLine(w.holdingBack);
  const build = olderBuildLine(w);
  const update = workerUpdateLine(w);
  const nowCol = nowColumn(w.now);
  // "free in about N min" counts down, but the list only redraws on an event: redraw every 30 s while a time shows.
  const [, setTick] = useState(0);
  useEffect(() => {
    if (!w.busyUntil) return;
    const t = setInterval(() => setTick((n) => n + 1), 30_000);
    return () => clearInterval(t);
  }, [w.busyUntil]);
  const free = freeAbout(w.busyUntil);
  return (
    // Enter opens the page only on the row itself: Enter on Remove or a library button inside it is that button's.
    <tr className="row-link" tabIndex={0} onClick={open} onKeyDown={(e) => e.target === e.currentTarget && e.key === "Enter" && open()}>
      <td className="wk-name">
        <b>{w.name}</b>
        <div className="muted sm wk-addr">{where}</div>
      </td>
      <td className="wk-state">
        <StatePill w={w} />
        {hold && <div className="muted sm wk-hold">{hold}</div>}
        {build && <div className="muted sm wk-hold">{build}</div>}
        {update && <div className="muted sm wk-hold">{update}</div>}
        {!w.local && (
          <button
            type="button"
            className="btn bad sm"
            aria-label={`Remove ${w.name}`}
            onClick={(e) => {
              e.stopPropagation();
              onRemove(w);
            }}
          >
            Remove
          </button>
        )}
        {libraryHold(w) && (
          <button
            type="button"
            className="btn sm"
            onClick={(e) => {
              e.stopPropagation();
              navigate(libraryPageHref(w.id));
            }}
          >
            {libraryHold(w)!.button}
          </button>
        )}
      </td>
      <td className="num tnum wk-slots">{filesAtOnce(w)}</td>
      <td className="wk-gpu">{encoderSummary(w.encoders)}</td>
      <td className="wk-now">
        {w.now.length === 0 && !free ? (
          "—"
        ) : (
          <>
            {nowCol.shown.map((n) => (
              <div key={n.jobId}>
                {n.file}
                <br />
                <span className="muted sm">
                  {n.step ? (
                    <>{n.step.name} · step {n.step.index} of {n.step.count}</>
                  ) : (
                    "Starting"
                  )}
                </span>
              </div>
            ))}
            {nowCol.more > 0 && <div className="muted sm">+{nowCol.more} more</div>}
            {free && <div className="muted sm">{free}</div>}
          </>
        )}
      </td>
      <td className="num tnum wk-done">{formatCount(w.doneToday)}</td>
      <td className="wk-sub muted sm">
        {where}
        {" · "}
        {encoderSummary(w.encoders)}
        {phoneNowText(w.now, w.busyUntil)}
        {hold && <div className="wk-hold-phone">{hold}</div>}
        {build && <div className="wk-hold-phone">{build}</div>}
        {update && <div className="wk-hold-phone">{update}</div>}
      </td>
    </tr>
  );
}

export function Workers() {
  const { query } = useLocation();
  const adding = query.get("add") === "1";
  // Reload when Add worker opens or closes, so a joined worker shows at once.
  const list = useApi(() => api.getWorkers(), [adding], ["workers"]);
  // The all-workers switch changes every worker's paused-for-all line, so the list reads again when it changes.
  useEffect(() => onSummaryChanged(list.reload), [list.reload]);
  const data = list.data;
  const addWorker = () => navigate("/workers?add=1");
  const [removing, setRemoving] = useState<Worker | null>(null);

  return (
    <>
      <div className="pagehead">
        <h1>Workers</h1>
        <span className="muted sm">The machines that convert files, and what each can do.</span>
        <span className="sp"></span>
        <button type="button" className="btn primary sm" onClick={addWorker}>Add worker</button>
      </div>

      <WaitingToJoin onAllowed={list.reload} />

      {data && data.length === 1 && data[0].local && (
        <div className="note">
          <span>
            Add a worker to convert files on another computer or a NAS as well. Each worker converts its own files, so more
            workers get more done at once.{" "}
            <button type="button" className="btn sm" onClick={addWorker}>Add worker</button>
          </span>
        </div>
      )}

      <section className="card" style={{ padding: 0 }}>
        {list.error && !data && (
          <p className="bad pad">
            Can't load workers.{" "}
            <button type="button" className="btn ghost sm" onClick={list.reload}>Try now</button>
          </p>
        )}
        {list.loading && !data && (
          <table className="tbl" aria-busy="true">
            <tbody>
              {[0, 1].map((i) => (
                <tr key={i}>
                  <td colSpan={6}>
                    <span className="skel" />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {data && data.length > 0 && (
          <table className="tbl wkr">
            <thead>
              <tr>
                <th>Worker</th>
                <th>State</th>
                <th className="num">Files at once</th>
                <th>Encoders</th>
                <th>Now</th>
                <th className="num">Done today</th>
              </tr>
            </thead>
            <tbody>
              {data.map((w) => (
                <WorkerRow key={w.id} w={w} onRemove={setRemoving} />
              ))}
            </tbody>
          </table>
        )}
      </section>

      {removing && <RemoveDialog w={removing} onClose={() => setRemoving(null)} onDone={() => { setRemoving(null); list.reload(); }} />}
      {adding && <AddWorker onClose={() => navigate("/workers")} />}
    </>
  );
}
