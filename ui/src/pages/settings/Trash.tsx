import { useDialogFocus } from "../../ui/useDialogFocus.ts";
import { useKeys } from "../../ui/useKeys.ts";
import { useState } from "react";
import { api, type TrashItem } from "../../api/index.ts";
import { useApi } from "../../api/useApi.ts";
import { LoadState, errText } from "./parts.tsx";
import { putBackConfirmText } from "../../format/trash.ts";

const dayMonth = (iso: string) => new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "short" });

// Settings > Trash (page 11): the originals kept after a conversion, newest first. Put back asks first, then puts the
// original back and removes the converted file. A refusal is one sentence in that file's row.
export function Trash() {
  const list = useApi(() => api.getTrash(), [], ["settings:trash"]);
  const [asking, setAsking] = useState<TrashItem | null>(null);
  const dlg = useDialogFocus<HTMLDivElement>(asking !== null);
  const [busy, setBusy] = useState(false);
  // Escape cancels the put-back question, on the page like the other dialogs (review-1117-506a32b).
  useKeys((e) => { if (e.key === "Escape" && asking && !busy) setAsking(null); });
  const [refused, setRefused] = useState<Record<string, { code: string; message: string }>>({});
  const [done, setDone] = useState<string | null>(null);
  if (!list.data) return <LoadState s={list} />;
  const items = list.data;

  const restore = async (item: TrashItem) => {
    setBusy(true);
    setDone(null);
    try {
      await api.restoreTrash(item.id);
      setAsking(null);
      setRefused((r) => {
        const next = { ...r };
        delete next[item.id];
        return next;
      });
      setDone(`Put back the original of ${item.file}.`);
      list.reload();
    } catch (e) {
      setAsking(null);
      const code = typeof (e as { code?: unknown })?.code === "string" ? (e as { code: string }).code : "";
      setRefused((r) => ({ ...r, [item.id]: { code, message: errText(e) } }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <h2 className="set-title">Trash</h2>
      <p className="hint">The originals kept after a conversion, newest first. How long they're kept is set in Processing.</p>
      {done && <p className="ok sm" role="status">{done}</p>}
      {items.length === 0 && <p className="muted">Nothing in the trash.</p>}
      <ul className="trash-list" aria-label="Trash">
        {items.map((item) => (
          <li key={item.id} className="trash-row">
            <div className="trash-main">
              <b>{item.file}</b>
              <span className="muted sm">
                {item.library} · {dayMonth(item.trashedAt)} · {item.daysLeft} {item.daysLeft === 1 ? "day" : "days"} left
              </span>
              {refused[item.id] && <p className="bad sm" role="alert">{refused[item.id].message}</p>}
            </div>
            {!(refused[item.id] && !api.restoreCanRetry(refused[item.id].code)) && (
              <button type="button" className="btn sm" disabled={busy} onClick={() => setAsking(item)}>
                Put back
              </button>
            )}
          </li>
        ))}
      </ul>
      {asking && (
        <div className="dlg" ref={dlg} role="dialog" aria-modal="true" aria-labelledby="trash-q">
          <h2 id="trash-q">{putBackConfirmText(asking)}</h2>
          {/* Cancel first: the dialog focuses its first control, and Put back deletes the converted file (review2-1117). */}
          <div className="row dlg-actions">
            <button type="button" className="btn" disabled={busy} onClick={() => setAsking(null)}>
              Cancel
            </button>
            <button type="button" className="btn primary" disabled={busy} onClick={() => restore(asking)}>
              Put back
            </button>
          </div>
        </div>
      )}
    </>
  );
}
