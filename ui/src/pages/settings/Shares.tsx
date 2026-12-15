import { useState } from "react";
import { api, type Share } from "../../api/index.ts";
import { useApi } from "../../api/useApi.ts";
import { LoadState, errText } from "./parts.tsx";

// Settings > Network shares (page 09): each saved share, Connected or Not connected, with Try again and Remove.
// Removing a share never touches files on it. A share a library uses is refused, and the page names the library.
export function Shares() {
  const list = useApi(() => api.getShares(), [], ["settings:shares"]);
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState<{ id: string; text: string } | null>(null);

  const tryAgain = (s: Share) => {
    setBusy(s.id);
    setErr(null);
    api.reconnectShare(s.id).then(
      () => list.reload(),
      (e: unknown) => setErr({ id: s.id, text: errText(e) }),
    ).finally(() => setBusy(null));
  };

  const remove = (s: Share) => {
    setBusy(s.id);
    setErr(null);
    api.deleteShare(s.id).then(
      () => list.reload(),
      (e: unknown) => {
        const text = errText(e);
        if ((e as { code?: string }).code !== "share_in_use") {
          setErr({ id: s.id, text });
          return;
        }
        api.getLibraries().then(
          (libs) => {
            const names = libs.filter((l) => l.shareId === s.id).map((l) => l.name);
            setErr({ id: s.id, text: names.length ? `${text} It's used by ${names.join(", ")}.` : text });
          },
          () => setErr({ id: s.id, text }),
        );
      },
    ).finally(() => setBusy(null));
  };

  if (!list.data) return <><h2 className="set-title">Network shares</h2><LoadState s={list} /></>;
  const host = list.data.mode === "host";
  return (
    <>
      <h2 className="set-title">Network shares</h2>
      {list.data.mode === "host"
        ? <p className="muted sm">{list.data.modeReason}</p>
        : <p className="muted sm">Removing a share never touches files on it.</p>}
      {list.data.items.length === 0 && (list.data.mode === "host"
        ? <p className="muted">No shares yet.</p>
        : <p className="muted">No shares yet. Add one from a library's folder.</p>)}
      {list.data.items.map((s) => (
        <section className="set-group" key={s.id}>
          <div className="set-row">
            <div className="set-lab">
              <b>{s.name}</b> <span className={s.connected ? "ok sm" : "bad sm"}>{s.connected ? "Connected" : "Not connected"}</span>
              <div className="hint">{s.address}</div>
              {!s.connected && s.reason && <div className="hint">{s.reason}</div>}
              {err?.id === s.id && <p className="bad sm" role="alert">{err.text}</p>}
            </div>
            <div className="set-ctl">
              {!s.connected && !host && <button type="button" className="btn sm" onClick={() => tryAgain(s)} disabled={busy === s.id}>Try again</button>}
              <button type="button" className="btn ghost sm" onClick={() => remove(s)} disabled={busy === s.id}>Remove</button>
            </div>
          </div>
        </section>
      ))}
    </>
  );
}
