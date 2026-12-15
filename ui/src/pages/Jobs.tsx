import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { jobWhen } from "../format/time.ts";
import { jobResultText, jobResultTone, jobStepText, progressCell, putBackSizesText } from "../format/job.ts";
import { navigate, Link, useLocation } from "../router.tsx";
import { api, formatCount, type Job, type JobCounts, type JobState } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { useLiveProgress } from "../ui/useLiveProgress.ts";
import { liveWhileRunning } from "../api/progressLive.ts";
import { OPTIONAL_COLUMNS, readHiddenColumns, saveHiddenColumns, type JobColumnKey } from "./jobColumns.ts";
import { listQuery, type Filters } from "./jobsFilterQuery.ts";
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

// The Filter popover: Escape closes it with focus back on its button, and a press outside closes it.
function usePopover() {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLSpanElement>(null);
  const btn = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!wrap.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [open]);
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape" && open) {
      setOpen(false);
      btn.current?.focus();
    }
  };
  return { open, setOpen, wrap, btn, onKeyDown };
}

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
  const f: Filters = {
    library: query.get("library") ?? "",
    workflow: query.get("workflow") ?? "",
    worker: query.get("worker") ?? "",
    from: query.get("from") ?? "",
    to: query.get("to") ?? "",
  };
  const filtered = Boolean(f.library || f.workflow || f.worker || f.from || f.to);
  const page = useApi(
    () =>
      api.getJobs({
        state,
        library: f.library || undefined,
        workflow: f.workflow || undefined,
        worker: f.worker || undefined,
        from: f.from || undefined,
        to: f.to || undefined,
      }),
    [state, f.library, f.workflow, f.worker, f.from, f.to],
    ["jobs"],
  );
  const counts = page.data?.counts;
  // The panel's ‹ › walk and Close keep this list's query, filters included.
  const filter = listQuery(state, f);
  const go = (next: Partial<Filters>, nextState: JobState | "all" = state) => navigate(`/jobs${listQuery(nextState, { ...f, ...next })}`);
  // Typing a date changes it once per keystroke: replace the URL so Back doesn't step through half-typed years.
  const setDay = (next: Partial<Filters>) => {
    history.replaceState(null, "", `/jobs${listQuery(state, { ...f, ...next })}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  };

  // Names for the chips and the choices: the lists the filters point at.
  const libs = useApi(() => api.getLibraries(), [], ["libraries"]);
  const flows = useApi(() => api.listWorkflows(), [], ["workflows"]);
  const workers = useApi(() => api.getWorkers(), [], ["workers"]);
  const nameOf = (list: { id: string; name: string }[] | undefined, id: string) => list?.find((x) => x.id === id)?.name ?? id;
  const chips: { key: keyof Filters; label: string }[] = [];
  if (f.library) chips.push({ key: "library", label: `Library: ${nameOf(libs.data, f.library)}` });
  if (f.workflow) chips.push({ key: "workflow", label: `Workflow: ${nameOf(flows.data, f.workflow)}` });
  if (f.worker) chips.push({ key: "worker", label: `Worker: ${nameOf(workers.data, f.worker)}` });
  if (f.from) chips.push({ key: "from", label: `From ${f.from}` });
  if (f.to) chips.push({ key: "to", label: `To ${f.to}` });

  // Closing a job's panel returns focus to its row once the list is back with its rows (the list re-mounts after the panel).
  // Only on the bare list: with a panel open its own focus wins. A list that fails to load uses the id up too, so a stale
  // id can't pull focus later (review2-1126-109676a).
  useEffect(() => {
    if (pathname !== "/jobs" || (!page.data && !page.error)) return;
    const id = takeJobToFocus();
    if (id && page.data) document.querySelector<HTMLElement>(`tr[data-job-id="${id}"]`)?.focus();
  }, [page.data, page.error, pathname]);

  const [hidden, setHidden] = useState<JobColumnKey[]>(readHiddenColumns);
  const cols = usePopover();
  const filters = usePopover();
  const colCount = 1 + OPTIONAL_COLUMNS.filter((c) => !hidden.includes(c.key)).length;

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
        <span className="jd-menu-wrap" ref={filters.wrap} onKeyDown={filters.onKeyDown}>
          <button ref={filters.btn} type="button" className="btn ghost sm" aria-expanded={filters.open} onClick={() => { cols.setOpen(false); filters.setOpen((o) => !o); }}>
            Filter
          </button>
          {filters.open && (
            <div className="jd-menu jobs-filter" role="group" aria-label="Filter jobs">
              <label>
                Library
                <select className="sel" value={f.library} onChange={(e) => go({ library: e.target.value })}>
                  <option value="">All libraries</option>
                  {libs.data?.map((l) => (
                    <option key={l.id} value={l.id}>{l.name}</option>
                  ))}
                </select>
              </label>
              <label>
                Workflow
                <select className="sel" value={f.workflow} onChange={(e) => go({ workflow: e.target.value })}>
                  <option value="">All workflows</option>
                  {flows.data?.map((w) => (
                    <option key={w.id} value={w.id}>{w.name}</option>
                  ))}
                </select>
              </label>
              <label>
                Worker
                <select className="sel" value={f.worker} onChange={(e) => go({ worker: e.target.value })}>
                  <option value="">All workers</option>
                  {workers.data?.map((w) => (
                    <option key={w.id} value={w.id}>{w.name}</option>
                  ))}
                </select>
              </label>
              <label>
                From
                <input className="inp" type="date" value={f.from} onChange={(e) => setDay({ from: e.target.value })} />
              </label>
              <label>
                To
                <input className="inp" type="date" value={f.to} onChange={(e) => setDay({ to: e.target.value })} />
              </label>
            </div>
          )}
        </span>
        <span
          className="jd-menu-wrap"
          ref={cols.wrap}
          onKeyDown={(e) => {
            // Escape closes the menu and puts focus back on its button.
            if (e.key === "Escape" && cols.open) {
              cols.setOpen(false);
              cols.btn.current?.focus();
            }
          }}
        >
          <button ref={cols.btn} type="button" className="btn ghost sm" aria-expanded={cols.open} onClick={() => { filters.setOpen(false); cols.setOpen((o) => !o); }}>
            Columns
          </button>
          {cols.open && (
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

      {chips.length > 0 && (
        <div className="jobs-chips">
          {chips.map((c) => (
            <button key={c.key} type="button" className="btn ghost sm" aria-label={`Remove filter ${c.label}`} onClick={() => go({ [c.key]: "" })}>
              {c.label} ×
            </button>
          ))}
        </div>
      )}
      {filtered && <p className="muted sm">The counts in the tabs follow these filters, not the tab you are on.</p>}

      <div className="tabs">
        {TABS.map((t) => (
          <Link key={t.key} to={`/jobs${listQuery(t.key, f)}`} aria-current={state === t.key ? "page" : undefined}>
            {t.label}
            <b>{counts ? formatCount(counts[t.count]) : "—"}</b>
          </Link>
        ))}
      </div>

      <section className="card" style={{ padding: 0 }}>
        {page.error && !page.data && (
          <p className="bad pad">
            {page.code === "invalid_request" ? (
              page.error
            ) : (
              <>
                Can't load jobs. <button type="button" className="btn ghost sm" onClick={page.reload}>Try now</button>
              </>
            )}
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
            {counts?.all === 0 && !filtered ? (
              <>
                Nothing has been converted yet. Jobs appear here once a library is scanned. <Link to="/libraries">Go to Libraries</Link>
              </>
            ) : filtered && counts?.all === 0 ? (
              "No jobs match these filters."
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
