import { paceLabel, paceWords } from "../format/pace.ts";
import { jobHint, progressLine, progressPill, sizeText } from "../format/job.ts";
import { clock, dayClock, dayName, dayOf } from "../format/time.ts";
import { Fragment, useState, type MouseEvent } from "react";
import { ApiError, api, formatBytes, formatCount, formatPct, formatSignedGB, type Attention, type Job, type Library } from "../api/index.ts";
import type { DaySeries, Series } from "../api/types.ts";
import { useApi } from "../api/useApi.ts";
import { savedTip, filesTip } from "../format/dayTip.ts";
import { Bars } from "../ui/Bars.tsx";
import { SampleBanner } from "../ui/SampleBanner.tsx";
import { Icon } from "../ui/Icon.tsx";
import { libraryStatus } from "../ui/libraryStatus.ts";
import { useLiveProgress } from "../ui/useLiveProgress.ts";
import { liveWhileRunning } from "../api/progressLive.ts";
import { Link, navigate } from "../router.tsx";
import { dashboardNoLibrary } from "../format/noLibrary.ts";

// Built exactly as draft-b/dashboard.html (see that file for the markup this mirrors). Batch 1, 11-26.

// The charts draw GB and job counts; the day records are bytes and counts.
const savedBars = (days: DaySeries[]): Series[] => [
  { c: "ok", v: days.map((d) => (d.freedBytes == null ? null : d.freedBytes / 1e9)) },
  { c: "trash", v: days.map((d) => (d.trashBytes == null ? null : d.trashBytes / 1e9)) },
];
const filesBars = (days: DaySeries[]): Series[] => [
  { c: "ok", v: days.map((d) => d.done) },
  { c: "text2", v: days.map((d) => d.skipped) },
  { c: "bad", v: days.map((d) => d.failed) },
];

// The dates under a chart: its first day, its middle day and today, from the same days the bars and tooltip use.
function Axis({ days }: { days: DaySeries[] }) {
  return (
    <div className="axis tnum">
      <span>{days[0] ? dayName(days[0].day) : ""}</span>
      <span>{days[14] ? dayName(days[14].day) : ""}</span>
      <span>Today</span>
    </div>
  );
}

function Lines({ lines }: { lines: string[] }) {
  return (
    <>
      {lines.map((l, i) => (
        <Fragment key={i}>
          {i > 0 && <br />}
          {l}
        </Fragment>
      ))}
    </>
  );
}

type ActionState = { s: "idle" } | { s: "busy" } | { s: "done"; line?: string } | { s: "failed"; message: string };

// A Needs attention row shows the server's sentences as they are. Its level sets the tile and pill tone, and its
// action runs through the method and path the server named.
function AttentionRow({ a }: { a: Attention }) {
  const [state, setState] = useState<ActionState>({ s: "idle" });
  const tone = a.level === "error" ? "bad" : "warn";
  const run = () => {
    const act = a.action;
    if (!act) return;
    setState({ s: "busy" });
    api.runAction(act.method, act.path, act.body).then(
      (r) => setState({ s: "done", line: r.line }),
      (e: unknown) => setState({ s: "failed", message: e instanceof ApiError ? e.message : "Couldn't do that." }),
    );
  };
  const pill = a.count > 1 ? `${a.count} times · ${clock(a.latestAt)}` : clock(a.latestAt);
  return (
    <li>
      <span className={`tile ${tone}`}>
        <Icon name="alert" />
      </span>
      <div className="main">
        {a.link ? (
          <Link className="name" to={a.link}>
            {a.what}
          </Link>
        ) : (
          <span className="name">{a.what}</span>
        )}
        <span className="hint">
          {a.means}{" "}
          {state.s === "busy" && (a.action?.path.endsWith("/capabilities/test") ? "Testing…" : "Working…")}
          {state.s === "done" &&
            (state.line ? (
              <>
                {state.line} {a.link && <Link to={a.link}>See on Workers</Link>}
              </>
            ) : (
              "Started."
            ))}
          {(state.s === "idle" || state.s === "failed") && a.action && (
            <button type="button" className="linklike" onClick={run}>
              {a.action.label}
            </button>
          )}
          {state.s === "failed" && <> {state.message}</>}
        </span>
      </div>
      <div className="side">
        <span className={`pill ${tone}`}>{pill}</span>
      </div>
    </li>
  );
}

function ConvertingRow({ j }: { j: Job }) {
  // The live frame, when one has come, is newer than the overview's copy of the job.
  const live = liveWhileRunning(j.state, useLiveProgress(j.id));
  const progress = live ?? j.progress;
  const step = live?.step ?? j.step;
  const encoder = live?.encoder ?? j.encoder ?? null;
  const pct = progress ? Math.min(100, Math.max(0, progress.pct)) : 0;
  const detail = progressLine(progress, encoder);
  const open = (e: MouseEvent<HTMLLIElement>) => {
    if ((e.target as HTMLElement).closest("a")) return;
    navigate(`/jobs/${j.id}/log`);
  };
  return (
    <li className="row-link" onClick={open}>
      <span className="tile">
        <Lines lines={j.tileLines ?? []} />
      </span>
      <div className="main">
        <Link className="name" to={`/jobs/${j.id}`}>
          {j.file}
        </Link>
        <div className="chips">
          <span>
            <Icon name="folder" />
            {j.library}
          </span>
          <span>
            <Icon name="worker" />
            {j.worker}
          </span>
          <span>started {j.startedAt ? clock(j.startedAt) : "—"}</span>
        </div>
        <span className="hint">{jobHint(j)}</span>
        {detail && <span className="hint tnum">{detail}</span>}
      </div>
      <div className="side">
        <span className="pill run">
          <Icon name="play" />
          {progressPill({ state: j.state, step, progress })}
        </span>
      </div>
      <div className="lbar bar ok">
        <i style={{ width: `${pct}%` }}></i>
      </div>
    </li>
  );
}

function LibraryRow({ l }: { l: Library }) {
  const status = libraryStatus(l);
  return (
    <tr>
      <td className="full">
        <b>{l.name}</b> <span className="muted sm">{l.path}</span>
      </td>
      <td data-l="Workflow">{l.workflow?.name ?? "—"}</td>
      <td className="num tnum" data-l="Files">{formatCount(l.files)}</td>
      <td className="num tnum" data-l="Waiting">{formatCount(l.waiting)}</td>
      <td className="num tnum" data-l="Saved">{l.savedBytes ? `${formatSignedGB(l.savedBytes)} · ${formatPct(l.savedPct)}` : "—"}</td>
      <td>
        <span className={`pill ${status.kind}`}>{status.label}</span>
      </td>
    </tr>
  );
}

export function Dashboard() {
  const overview = useApi(() => api.getOverview(), [], ["overview"]);
  const attention = useApi(() => api.getAttention(), [], ["overview"]);
  const workers = useApi(() => api.getWorkers(), [], ["workers"]);
  const o = overview.data;
  const noLibrary = o ? dashboardNoLibrary(o.waiting.count, workers.data ?? []) : null;
  const down = !!overview.error;
  const UNREACHABLE = "Can't change this while the server can't be reached";

  return (
    <>
      <div className="pagehead">
        <h1>Dashboard</h1>
        <span className="sp"></span>
        <button
          type="button"
          className={`btn ghost sm${down ? " dis" : ""}`}
          disabled={down}
          title={down ? UNREACHABLE : undefined}
          onClick={() => void api.scanAllLibraries()}
        >
          <Icon name="refresh" />
          Scan all
        </button>
      </div>

      <SampleBanner group="overview" text="these numbers and the Needs attention list are made up. The dashboard isn't connected yet." />
      {overview.loading && !o && <p className="muted">Loading…</p>}
      {overview.error && !o && (
        <section className="card">
          <p className="bad">Can't load the dashboard. Trying again.</p>
          <button type="button" className="btn ghost sm" onClick={overview.reload}>
            Try now
          </button>
        </section>
      )}

      {o && (
        <>
          <div className="kpis">
            <div className="kpi">
              <span className="l">Freed</span>
              <span className="v ok">{formatSignedGB(o.freed.totalBytes)}</span>
              <span className="d">{o.freed.todayBytes < 0 ? "" : "+"}{formatSignedGB(o.freed.todayBytes)} today</span>
            </div>
            <div className="kpi">
              <span className="l">Converted</span>
              <span className="v ">{formatCount(o.converted.total)}</span>
              <span className="d">{o.converted.perDay} / day</span>
            </div>
            <div className="kpi">
              <span className="l">Waiting</span>
              <span className="v ">{formatCount(o.waiting.count)}</span>
              <span className="d">{o.waiting.nextScanAt ? <>next {dayClock(o.waiting.nextScanAt)}</> : "no scan scheduled"}</span>
            </div>
            <div className="kpi">
              <span className="l">Failed 24 h</span>
              <span className={o.failed24h.count > 0 ? "v bad" : "v "}>{o.failed24h.count}</span>
              {o.last24h.done + o.last24h.skipped + o.last24h.failed > 0 && <span className="d">{formatPct(o.failed24h.pct)}</span>}
            </div>
            <div className="kpi">
              <span className="l">Avg shrink</span>
              {o.avgShrink.secPerGB === 0 ? (
                <>
                  <span className="v ">—</span>
                  <span className="d">No conversions this week</span>
                </>
              ) : (
                <>
                  <span className="v ">{formatPct(o.avgShrink.pct)}</span>
                  <span className="d">{paceLabel(o.avgShrink.secPerGB)} per GB to convert</span>
                </>
              )}
            </div>
          </div>

          {noLibrary && (
            <div className="note">
              <span>
                Files are waiting, and {noLibrary.name} is idle because {noLibrary.why}.{" "}
                <Link to={noLibrary.href}>{noLibrary.link}</Link>
              </span>
            </div>
          )}

          {o.libraries.length === 0 ? (
            // No libraries yet: the one card, and its button goes to Libraries > Add. The other cards have nothing to show yet.
            <section className="card wide">
              <h2>Add your first library</h2>
              <p>
                <Link className="btn primary" to="/libraries?add=1">
                  Add library
                </Link>
              </p>
            </section>
          ) : (
          <div className="grid2">
            <section className="card wide">
              <h2>
                Needs attention <span className="muted" style={{ textTransform: "none", letterSpacing: 0, fontFamily: "var(--sans)" }}>{attention.data?.length ?? 0}</span>
                <Link className="more" to="/jobs?state=failed">failed jobs →</Link>
              </h2>
              {attention.data && attention.data.length === 0 && <p className="muted">Nothing needs attention.</p>}
              {attention.data && attention.data.length > 0 && (
                <ul className="rows">
                  {attention.data.map((a) => (
                    <AttentionRow key={a.id} a={a} />
                  ))}
                </ul>
              )}
            </section>

            <section className="card">
              <h2>
                Space saved
                <Link className="more" to="/jobs?state=done">Done jobs</Link>
              </h2>
              <div className="big tnum ok">
                {formatSignedGB(o.freed.totalBytes)}
                <small>freed</small>
              </div>
              <div className="sub tnum">
                <span>
                  {o.freed.nextReleaseBytes != null && o.freed.nextReleaseAt && (
                    <>{sizeText(o.freed.nextReleaseBytes)} more on {dayOf(o.freed.nextReleaseAt)}, when originals leave the trash · </>
                  )}
                  <Link to="/settings/processing"><span className="trash-t">{formatBytes(o.freed.inTrashBytes)} in the trash</span></Link>
                </span>
                <span>
                  New files are <b>{formatPct(o.avgShrink.pct)}{o.avgShrink.pct < 0 ? "" : " smaller"}</b> on average
                </span>
              </div>
              <ul className="legend">
                <li>
                  <i style={{ background: "var(--ok)" }}></i>Freed
                </li>
                <li>
                  <i style={{ background: "var(--trash)" }}></i>In the trash
                </li>
              </ul>
              <Bars
                series={savedBars(o.series.days)}
                tip={(i) => savedTip(o.series.days[i])}
                label="Space saved by day, last 30 days"
              />
              <Axis days={o.series.days} />
            </section>

            <section className="card">
              <h2>
                Files converted
                <Link className="more" to="/jobs">All jobs</Link>
              </h2>
              <div className="big tnum">
                {formatCount(o.converted.total)}
                <small>all time</small>
              </div>
              <div className="sub tnum">
                <span>
                  <b>{o.converted.perDay} per day</b> lately · last 24 h: {o.last24h.done} done, {o.last24h.skipped} skipped,{" "}
                  <Link to="/jobs?state=failed">{o.last24h.failed} failed</Link>
                </span>
                {o.avgShrink.secPerGB > 0 && (
                  <span>
                    About <b>{paceWords(o.avgShrink.secPerGB)}</b> of converting per GB on this computer
                  </span>
                )}
              </div>
              <ul className="legend">
                <li>
                  <i style={{ background: "var(--ok)" }}></i>Done
                </li>
                <li>
                  <i style={{ background: "var(--text2)" }}></i>Skipped
                </li>
                <li>
                  <i style={{ background: "var(--bad)" }}></i>Failed
                </li>
              </ul>
              <Bars series={filesBars(o.series.days)} tip={(i) => filesTip(o.series.days[i])} label="Files by day, last 30 days" />
              <Axis days={o.series.days} />
            </section>

            <section className="card wide">
              <h2>
                Converting now
                <span className="muted" style={{ textTransform: "none", letterSpacing: 0, fontFamily: "var(--sans)" }}>
                  {o.running.length} / 3 slots
                </span>
                <Link className="more" to="/jobs?state=running">all jobs →</Link>
              </h2>
              {o.running.length === 0 && <p className="muted">Nothing is converting right now.</p>}
              {o.running.length > 0 && (
                <ul className="rows">
                  {o.running.map((j) => (
                    <ConvertingRow key={j.id} j={j} />
                  ))}
                </ul>
              )}
            </section>

            <section className="card wide">
              <h2>
                Libraries
                <Link className="more" to="/libraries">libraries →</Link>
              </h2>
              {o.libraries.length > 0 && (
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>Library</th>
                      <th>Workflow</th>
                      <th className="num">Files</th>
                      <th className="num">Waiting</th>
                      <th className="num">Saved</th>
                      <th>Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    {o.libraries.map((l) => (
                      <LibraryRow key={l.id} l={l} />
                    ))}
                  </tbody>
                </table>
              )}
            </section>
          </div>
          )}
        </>
      )}
    </>
  );
}
