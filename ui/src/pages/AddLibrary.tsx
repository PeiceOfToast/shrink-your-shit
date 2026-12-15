import { useDialogFocus } from "../ui/useDialogFocus.ts";
import { useState } from "react";
import { api, ApiError, formatBytes, formatCount, type FolderCheck, type Library, type Watch } from "../api/index.ts";
import { useKeys } from "../ui/useKeys.ts";
import { suggestFolder } from "./folderFind.ts";
import { LibrarySource, NO_SOURCE, baseName, toProblem, type Problem, type Source } from "./LibrarySource.tsx";

// Add library, a side panel (draft A, drafts/add-library/a-side-panel.html#open). No workflow here: the new library's
// panel opens after Add so one can be picked.

const WATCH: { value: Watch; label: string }[] = [
  { value: "hourly", label: "Hourly" },
  { value: "daily", label: "Daily" },
  { value: "weekly", label: "Weekly" },
];

export function AddLibrary({ onClose, onAdded }: { onClose: () => void; onAdded: (l: Library) => void }) {
  const dlg = useDialogFocus<HTMLElement>(true);
  const [src, setSrc] = useState<Source>(NO_SOURCE);
  const [name, setName] = useState("");
  const [nameTouched, setNameTouched] = useState(false);
  const [watch, setWatch] = useState<Watch>("daily");
  const [check, setCheck] = useState<FolderCheck | null>(null);
  const [problem, setProblem] = useState<Problem | null>(null);
  // A "Did you mean" for the folder typed when Add was pressed; it is shown only while that text is still there.
  const [suggest, setSuggest] = useState<{ typed: string; to: string } | null>(null);
  const [busy, setBusy] = useState(false);

  useKeys((e) => {
    if (e.key === "Escape") onClose();
  });

  // Changing the folder fills the name from it, unless the person has typed one, and clears the last check.
  const change = (patch: Partial<Source>) => {
    setSrc((s) => ({ ...s, ...patch }));
    if (patch.path !== undefined) {
      if (!nameTouched) setName(baseName(patch.path));
      setCheck(null);
      setProblem(null);
      setSuggest(null);
    }
  };

  const runCheck = async () => {
    setBusy(true);
    setProblem(null);
    try {
      if (src.where === "local") setCheck(await api.checkFolder({ path: src.path.trim() }));
      else if (src.shareId) setCheck(await api.checkFolder({ shareId: src.shareId }));
      else throw new ApiError("share_untested", "Test the connection first.");
    } catch (e) {
      setProblem(toProblem(e));
    } finally {
      setBusy(false);
    }
  };

  const add = async () => {
    setBusy(true);
    setProblem(null);
    setSuggest(null);
    try {
      if (!name.trim()) throw new ApiError("name_required", "Give the library a name.", "name");
      if (src.where === "share" && !src.testRes) throw new ApiError("share_untested", "Test the connection first.");
      let shareId = src.shareId;
      if (src.where === "share" && !shareId) {
        // The share is saved here, once. A retry after a failed add reuses the saved id (kept on the page).
        const auth = src.guest
          ? { address: src.address, guest: true }
          : { address: src.address, username: src.user || undefined, password: src.password || undefined, guest: false };
        const created = await api.createShare(auth);
        setSrc((s) => ({ ...s, shareId: created.id }));
        if (!created.connected) throw new ApiError("share_not_connected", created.reason ?? "The share is saved but not connected.");
        shareId = created.id;
      }
      const lib = await api.createLibrary({
        name: name.trim(),
        path: src.where === "local" ? src.path.trim() : undefined,
        shareId: src.where === "share" ? shareId! : undefined,
        watch,
      });
      onAdded(lib);
    } catch (e) {
      setProblem(toProblem(e));
      if (src.where === "local" && e instanceof ApiError && e.field === "path") {
        const typed = src.path.trim();
        const to = await suggestFolder(typed, api.getFolders).catch(() => null);
        if (to) setSuggest({ typed, to });
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="scrim" onClick={onClose} />
      <aside className="ov panel" ref={dlg} role="dialog" aria-modal="true" aria-labelledby="add-lib-title">
        <div className="ovh">
          <h2 id="add-lib-title">Add library</h2>
          <span className="sp"></span>
          <button type="button" className="btn ghost sm" onClick={onClose} aria-label="Close">
            Close
          </button>
        </div>

        <div className="ovb">
          {problem && <p className="err" role="alert">{problem.message}</p>}
          {suggest && suggest.typed === src.path.trim() && (
            <button
              type="button"
              className="btn ghost sm"
              style={{ display: "block", width: "100%", height: "auto", whiteSpace: "normal", overflowWrap: "anywhere", textAlign: "left", marginTop: 8 }}
              onClick={() => {
                change({ path: suggest.to });
                setSuggest(null);
              }}
            >
              Did you mean <span className="mono">{suggest.to}</span>?
            </button>
          )}

          <LibrarySource value={src} onChange={change} onProblem={setProblem} onBusy={setBusy} />

          <div className="field">
            <span className="lbl">Name</span>
            <input
              className="inp"
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                setNameTouched(true);
              }}
              placeholder="Filled in from the folder"
              aria-label="Name"
            />
          </div>

          <div className="field">
            <div className="row">
              <span className="lbl">Check this folder</span>
              <span className="sp" style={{ flex: 1 }}></span>
              {src.where !== "share" && (
                <button type="button" className="btn sm" onClick={runCheck} disabled={busy}>Check</button>
              )}
            </div>
            {check ? (
              <div className="check">
                <div className="nums">
                  <div>
                    <b>{formatCount(check.videos)}</b>
                    <span>videos found</span>
                  </div>
                  <div>
                    <b>{formatBytes(check.sizeBytes)}</b>
                    <span>in total</span>
                  </div>
                </div>
                {check.problems.map((p) => (
                  <span key={p.code} className="err">{p.message}</span>
                ))}
                <span className="hint">Checking reads the folder only; nothing is queued.</span>
              </div>
            ) : (
              <span className="hint">Counts the videos in it before you add it.</span>
            )}
          </div>

          <details className="adv">
            <summary>
              More options <span className="muted">· watching</span>
            </summary>
            <div>
              <div className="field">
                <label className="lbl" htmlFor="add-watch">Look for new and changed files</label>
                <select id="add-watch" className="sel" style={{ width: "auto" }} value={watch} onChange={(e) => setWatch(e.target.value as Watch)}>
                  {WATCH.map((w) => (
                    <option key={w.value} value={w.value}>{w.label}</option>
                  ))}
                </select>
              </div>
            </div>
          </details>

          <p className="hint" style={{ margin: 0 }}>
            You pick its workflow next. Until then its videos are counted, but nothing is converted.
          </p>
        </div>

        <div className="ovf">
          <span className="sp"></span>
          <button type="button" className="btn sm" onClick={onClose}>Cancel</button>
          <button type="button" className="btn primary sm" onClick={add} disabled={busy}>Add library</button>
        </div>
      </aside>
    </>
  );
}
