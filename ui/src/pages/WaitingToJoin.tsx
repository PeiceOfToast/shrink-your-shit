import { useEffect, useState } from "react";
import { api, type JoinRequest } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { joinRequestFacts } from "../format/joinRequest.ts";
import { errorText } from "./workerParts.tsx";

// Waiting to join (page 10): the machines that asked to join, each with Allow or Deny. It reads its own list, so a request
// shows here whether or not the Add worker card is open. Nothing is shown when no request waits.
export function WaitingToJoin({ onAllowed }: { onAllowed: () => void }) {
  const requests = useApi(() => api.listJoinRequests(), [], ["join-requests"]);
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  // useApi drops the data when a reload fails. The last list read is kept here, so a failed background read does not
  // hide the requests that still wait.
  const [last, setLast] = useState<JoinRequest[]>([]);
  useEffect(() => {
    if (requests.data) setLast(requests.data);
  }, [requests.data]);

  // A request answered elsewhere, or gone, is refused by the server with its own sentence; the list is read again so the
  // page shows what is still waiting.
  const answer = (r: JoinRequest, allow: boolean) => {
    setBusy(r.id);
    setErr(null);
    const done = allow ? api.allowJoinRequest(r.id) : api.denyJoinRequest(r.id);
    done.then(
      () => {
        setBusy(null);
        if (allow) onAllowed();
        requests.reload();
      },
      (e: unknown) => {
        setBusy(null);
        setErr(errorText(e));
        requests.reload();
      },
    );
  };

  const waiting = requests.data ?? last;
  if (waiting.length === 0 && !err && !requests.error) return null;
  return (
    <section className="card" aria-labelledby="waiting-title" style={{ marginBottom: 16 }}>
      <h2 id="waiting-title" className="h3">Waiting to join</h2>
      {requests.error && <p className="err" role="alert">Can't load join requests.</p>}
      {err && <p className="err" role="alert">{err}</p>}
      {waiting.map((r) => {
        const f = joinRequestFacts(r);
        return (
          <div key={r.id} className="row" style={{ flexWrap: "wrap", alignItems: "center", gap: 8, padding: "8px 0" }}>
            <div style={{ minWidth: 0, flex: "1 1 220px" }}>
              <b>{f.title}</b>
              <div className="muted sm">
                {f.platform} · {f.encoders}
                {r.version ? ` · ${r.version}` : ""} · {f.asked}
              </div>
            </div>
            <button type="button" className="btn primary sm" aria-label={`Allow ${f.title}`} onClick={() => answer(r, true)} disabled={busy !== null}>Allow</button>
            <button type="button" className="btn ghost sm" aria-label={`Deny ${f.title}`} onClick={() => answer(r, false)} disabled={busy !== null}>Deny</button>
          </div>
        );
      })}
    </section>
  );
}
