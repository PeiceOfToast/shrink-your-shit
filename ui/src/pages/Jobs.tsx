import { useEffect, useRef, useState } from "react";
import { jobWhen } from "../format/time.ts";
import { jobResultText, jobResultTone, jobStepText, progressCell, putBackSizesText } from "../format/job.ts";
import { navigate, Link, useLocation } from "../router.tsx";
import { api, formatCount, type Job, type JobCounts, type JobState } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { useLiveProgress } from "../ui/useLiveProgress.ts";
import { liveWhileRunning } from "../api/progressLive.ts";
import { OPTIONAL_COLUMNS, readHiddenColumns, saveHiddenColumns, type JobColumnKey } from "./jobColumns.ts";
import { takeJobToFocus } from "./returnFocus.ts";

// Built exactly as draft-b/jobs.html. The only addition is the row click (opens /jobs/:id, with the list's filter kept).

const TABS: { key: JobState | "all"; label: string; count: keyof JobCounts }[] = [
  { key: "all", label: "All", count: "all" },
  { key: "waiting", label: "Waiting", count: "waiting" },
  { key: "running", label: "Running", count: "running" },
  { key: "failed", label: "Failed", count: "failed" },
  { key: "done", label: "Done", count: "done" },
  { key: "skipped", label: "Skipped", count: "skipped" },
];

export const PILL: Record<JobState, { cls: string; label: string }> = {
  waiting: { cls: "", label: "Waiting" },
  running: { cls: "run", label: "Running" },
  done: { cls: "ok", label: "Done" },
  failed: { cls: "bad", label: "Failed" },
  skipped: { cls: "skip", label: "Skipped" },
  cancelled: { cls: "skip", label: "Stopped" },
};

type Hidden = readonly JobColumnKey[];

// The Progress column: the live frame when one has come, else the overview's copy; a dash until a real percent.
function ProgressCell({ j }: { j: Job }) {
  const live = liveWhileRunning(j.state, useLiveProgress(j.id));
  return <td className="num tnum" data-l="Progress">{progressCell(live ?? j.progress)}</td>;
}

// The header and the row use the same hidden list, so a column is either in both or in neither.
function JobsHead({ hidden }: { hidden: Hidden }) {
  return (
    <thead>
      <tr>
        {!hidden.includes("status") && <th>Status</th>}
        <th>File</th>
        {!hidden.includes("step") && <th>Step</th>}
        {!hidden.includes("progress") && <th className="num">Progress</th>}
        {!hidden.includes("when") && <th className="num">When</th>}
        {!hidden.includes("result") && <th className="num">Result</th>}
      </tr>
    </thead>
  );
}

// WorkerPage's recent jobs pass no hidden list and keep every column.
export function JobRow({ j, filter, hidden = [] }: { j: Job; filter: string; hidden?: Hidden }) {
  const open = () => navigate(`/jobs/${j.id}${filter}`);
  // A running job's step follows its live frame, like the card; the overview's step is the fallback.
  const live = liveWhileRunning(j.state, useLiveProgress(j.id));
  return (
    <tr className="row-link" data-job-id={j.id} tabIndex={0} onClick={open} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); open(); } }}>
      {!hidden.includes("status") && (
        <td className="full">
          <span className={`pill ${PILL[j.state].cls}`}>{PILL[j.state].label}</span>
        </td>
      )}
      <td className="full">
        <b>{j.file}</b>
        <br />
        <span className="muted sm">{[j.library, j.workflow, j.worker].filter(Boolean).join(" · ")}</span>
      </td>
      {!hidden.includes("step") && (
        <td data-l="Step">
          <span className="nowrap">{jobStepText({ ...j, step: live?.step ?? j.step })}</span>
        </td>
      )}
      {!hidden.includes("progress") && <ProgressCell j={j} />}
      {!hidden.includes("when") && <td className="num tnum" data-l="When">{jobWhen(j, (live ?? j.progress)?.etaMs ?? null)}</td>}
      {!hidden.includes("result") && (
        <td className="num tnum" data-l="Result">
          <span className={jobResultTone(j)}>{jobResultText(j)}</span>
          {j.putBack && (
            <>
              <br />
              <span className="muted sm">{putBackSizesText(j.result.sizeBefore, j.result.sizeAfter)}</span>
            </>
          )}
        </td>
      )}
    </tr>
  );
}

export function Jobs() {
  const { query, pathname } = useLocation();
  const raw = query.get("state");
  const state = (TABS.find((t) => t.key === raw)?.key ?? "all") as JobState | "all";
  const page = useApi(() => api.getJobs({ state }), [state], ["jobs"]);
  const counts = page.data?.counts;
  // The panel's ‹ › walk and Close keep this list's filter.
  const filter = state === "all" ? "" : `?state=${state}`;
  // Closing a job's panel returns focus to its row once the list is back with its rows (the list re-mounts after the panel).
  // Only on the bare list: with a panel open its own focus wins. A list that fails to load uses the id up too, so a stale
  // id can't pull focus later (review2-1126-109676a).
  useEffect(() => {
    if (pathname !== "/jobs" || (!page.data && !page.error)) return;
    const id = takeJobToFocus();
    if (id && page.data) document.querySelector<HTMLElement>(`tr[data-job-id="${id}"]`)?.focus();
  }, [page.data, page.error, pathname]);

  const [hidden, setHidden] = useState<JobColumnKey[]>(readHiddenColumns);
  const [colsOpen, setColsOpen] = useState(false);
  const colsWrap = useRef<HTMLSpanElement>(null);
  const colsBtn = useRef<HTMLButtonElement>(null);
  const colCount = 1 + OPTIONAL_COLUMNS.filter((c) => !hidden.includes(c.key)).length;

  // A press outside the Columns menu closes it.
  useEffect(() => {
    if (!colsOpen) return;
    const onDown = (e: PointerEvent) => {
      if (!colsWrap.current?.contains(e.target as Node)) setColsOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [colsOpen]);

  const toggleColumn = (key: JobColumnKey) => {
    const next = hidden.includes(key) ? hidden.filter((k) => k !== key) : [...hidden, key];
    setHidden(next);
    saveHiddenColumns(next);
  };

  return (
    <>
      <div className="pagehead jobs-head">
        <h1>Jobs</h1>
        <span className="muted sm">Every file the workers picked up, and what happened to it.</span>
        <span className="sp"></span>
        <button type="button" className="btn ghost sm">Filter</button>
        <span
          className="jd-menu-wrap"
          ref={colsWrap}
          onKeyDown={(e) => {
            // Escape closes the menu and puts focus back on its button.
            if (e.key === "Escape" && colsOpen) {
              setColsOpen(false);
              colsBtn.current?.focus();
            }
          }}
        >
          <button ref={colsBtn} type="button" className="btn ghost sm" aria-expanded={colsOpen} onClick={() => setColsOpen((o) => !o)}>
            Columns
          </button>
          {colsOpen && (
            <div className="jd-menu" role="group" aria-label="Columns shown">
              {OPTIONAL_COLUMNS.map((c) => (
                <label key={c.key}>
                  <input type="checkbox" checked={!hidden.includes(c.key)} onChange={() => toggleColumn(c.key)} />
                  {c.label}
                </label>
              ))}
            </div>
          )}
        </span>
      </div>

      <div className="tabs">
        {TABS.map((t) => (
          <Link key={t.key} to={t.key === "all" ? "/jobs" : `/jobs?state=${t.key}`} aria-current={state === t.key ? "page" : undefined}>
            {t.label}
            <b>{counts ? formatCount(counts[t.count]) : "—"}</b>
          </Link>
        ))}
      </div>

      <section className="card" style={{ padding: 0 }}>
        {page.error && !page.data && (
          <p className="bad pad">
            Can't load jobs. <button type="button" className="btn ghost sm" onClick={page.reload}>Try now</button>
          </p>
        )}
        {page.loading && !page.data && (
          <table className="tbl jobs-list" aria-busy="true">
            <JobsHead hidden={hidden} />
            <tbody>
              {[0, 1, 2, 3, 4].map((i) => (
                <tr key={i}>
                  <td className="full" colSpan={colCount}>
                    <span className="skel" />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {page.data && page.data.items.length === 0 && (
          <p className="muted pad">
            {counts?.all === 0 ? (
              <>
                Nothing has been converted yet. Jobs appear here once a library is scanned. <Link to="/libraries">Go to Libraries</Link>
              </>
            ) : (
              "Nothing in this tab."
            )}
          </p>
        )}
        {page.data && page.data.items.length > 0 && (
          <table className="tbl jobs-list">
            <JobsHead hidden={hidden} />
            <tbody>
              {page.data.items.map((j) => (
                <JobRow key={j.id} j={j} filter={filter} hidden={hidden} />
              ))}
            </tbody>
          </table>
        )}
      </section>
    </>
  );
}
