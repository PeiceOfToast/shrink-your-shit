import { useEffect, useState } from "react";
import { api } from "../api/index.ts";
import { useApi } from "../api/useApi.ts";
import { currentListing } from "./folderPick.ts";
import { missingNote, nearestFolder } from "./folderFind.ts";

// Browses folders on this server (GET /api/v2/folders). Picking a folder means "use this one".
// A typed start that isn't there opens at its nearest folder that is, with a line saying so. The typed text stays in
// the field until the person picks with Use this folder.
export function FolderBrowser({ start, onPick }: { start?: string; onPick: (path: string) => void }) {
  const [cur, setCur] = useState(start || "/media");
  const [notice, setNotice] = useState<string | null>(null);
  // The folder the notice is about: it goes once the person moves to another folder.
  const [noticeAt, setNoticeAt] = useState<string | null>(null);
  const dir = useApi(() => api.getFolders(cur), [cur], []);
  const { path, listing } = currentListing(cur, dir);

  useEffect(() => {
    if (!start || cur !== start || !dir.error || notice) return;
    let alive = true;
    nearestFolder(start, api.getFolders).then((f) => {
      if (!alive || !f || f.path === start) return;
      setNotice(missingNote(start, f.path));
      setNoticeAt(f.path);
      setCur(f.path);
    });
    return () => {
      alive = false;
    };
  }, [start, cur, dir.error, notice]);

  useEffect(() => {
    if (notice && cur !== noticeAt) setNotice(null);
  }, [cur, notice, noticeAt]);

  return (
    <div className="field">
      {notice && <p className="hint" style={{ margin: 0 }}>{notice}</p>}
      <div className="row">
        <span className="mono sm" style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>{path}</span>
        {listing?.parent && (
          <button type="button" className="btn ghost sm" onClick={() => setCur(listing.parent!)}>
            Up
          </button>
        )}
        <button type="button" className="btn primary sm" onClick={() => onPick(path)}>
          Use this folder
        </button>
      </div>
      <div className="tree" role="listbox" aria-label="Folders on this server">
        {dir.error && <p className="err" style={{ padding: 10 }}>{dir.error}</p>}
        {listing?.folders.map((f) => (
          <button key={f.path} type="button" onClick={() => setCur(f.path)}>
            {f.name}
          </button>
        ))}
        {dir.loading && <p className="muted" style={{ padding: 10 }}>Loading…</p>}
        {listing && listing.folders.length === 0 && <p className="muted" style={{ padding: 10 }}>No folders inside.</p>}
      </div>
    </div>
  );
}
