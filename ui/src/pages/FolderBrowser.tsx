import { useEffect, useReducer, useRef, useState, type ReactNode } from "react";
import { api } from "../api/index.ts";
import { cleanPath, missingNote, nearestFolder } from "./folderFind.ts";
import { FolderCache, ancestorChain, startPick } from "./folderTree.ts";

// Browses folders on this server (GET /api/v2/folders) as a tree: a folder's toggle opens it in place, its name
// selects it, and Use this folder picks the selected folder. Plain buttons in nested lists; the toggles carry
// aria-expanded. The tree opens along the path the server reports for the start, so the folders above and beside it
// show. A typed start that isn't there opens at its nearest folder that is, with a line saying so. The typed text
// stays in the field until the person picks with Use this folder.
export function FolderBrowser({ start, onPick }: { start?: string; onPick: (path: string) => void }) {
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  const cache = useRef<FolderCache | null>(null);
  if (cache.current === null) cache.current = new FolderCache(api.getFolders, redraw);
  // Set once the person selects or opens a folder: the start lookup then leaves their choices alone.
  const acted = useRef(false);
  const [root, setRoot] = useState("/");
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [selected, setSelected] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // A new start (LibraryPanel passes the typed folder on every keystroke) starts the tree again from its lookup.
  useEffect(() => {
    let alive = true;
    const given = (start ?? "").trim() !== "";
    const want = cleanPath(given ? start! : "/media");
    acted.current = false;
    setSelected(null);
    setNotice(null);
    setExpanded(new Set());
    setRoot("/");
    nearestFolder(want, api.getFolders).then(async (f) => {
      if (!alive) return;
      // No answer (nothing listed, or an unreachable share): no claim about the folder, and nothing selected.
      if (!f) {
        if (given) setNotice(`Couldn't open ${want}.`);
        return;
      }
      const chain = await ancestorChain(f, api.getFolders);
      if (!alive) return;
      setRoot(chain[0]);
      setSelected((s) => startPick({ selected: s, acted: acted.current }, f.path, chain).selected);
      const opened = startPick({ selected: null, acted: acted.current }, f.path, chain).opened;
      if (opened) setExpanded(new Set(opened));
      setNotice(given && f.path !== want ? missingNote(want, f.path) : null);
    });
    return () => {
      alive = false;
    };
  }, [start]);

  // Every open folder's children are loaded once (FolderCache); a closed folder keeps what was loaded.
  useEffect(() => {
    for (const p of expanded) cache.current?.ensure(p);
  }, [expanded]);

  const toggle = (path: string) => {
    acted.current = true;
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const choose = (path: string) => {
    acted.current = true;
    setSelected(path);
    setNotice(null);
  };

  // One folder and, when open, its children. Each shows its own loading or error.
  const node = (path: string, name: string, depth: number): ReactNode => {
    const isOpen = expanded.has(path);
    const entry = cache.current?.get(path);
    return (
      <li key={path}>
        <div className="row" style={{ paddingLeft: depth * 14, alignItems: "center", justifyContent: "flex-start", gap: 4, flexWrap: "nowrap" }}>
          <button
            type="button"
            className="btn ghost sm"
            aria-expanded={isOpen}
            aria-label={`${isOpen ? "Close" : "Open"} ${name}`}
            style={{ width: "auto", flex: "0 0 auto" }}
            onClick={() => toggle(path)}
          >
            {isOpen ? "▾" : "▸"}
          </button>
          <button
            type="button"
            className="btn ghost sm"
            aria-current={selected === path ? "true" : undefined}
            style={{ width: "auto", flex: "1 1 auto", minWidth: 0, textAlign: "left", overflowWrap: "anywhere", fontWeight: selected === path ? 700 : undefined }}
            onClick={() => choose(path)}
          >
            {name}
          </button>
        </div>
        {isOpen && (
          <ul style={{ listStyle: "none", margin: 0, padding: 0 }}>
            {(!entry || entry.status === "loading") && <li className="muted" style={{ paddingLeft: (depth + 1) * 14 }}>Loading…</li>}
            {entry?.status === "error" && <li className="err" style={{ paddingLeft: (depth + 1) * 14 }}>{entry.message}</li>}
            {entry?.status === "ok" && entry.folders.length === 0 && (
              <li className="muted" style={{ paddingLeft: (depth + 1) * 14 }}>No folders inside.</li>
            )}
            {entry?.status === "ok" && entry.folders.map((f) => node(f.path, f.name, depth + 1))}
          </ul>
        )}
      </li>
    );
  };

  return (
    <div className="field">
      {notice && <p className="hint" style={{ margin: 0 }}>{notice}</p>}
      <div className="row">
        <span className="mono sm" style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>
          {selected ?? "Opening…"}
        </span>
        <button type="button" className="btn primary sm" disabled={selected === null} onClick={() => selected && onPick(selected)}>
          Use this folder
        </button>
      </div>
      <ul className="tree" aria-label="Folders on this server" style={{ listStyle: "none", margin: 0, padding: 4 }}>
        {node(root, root, 0)}
      </ul>
    </div>
  );
}
