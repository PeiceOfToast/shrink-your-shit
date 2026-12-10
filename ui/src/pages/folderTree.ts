import { cleanPath, type ListFolders } from "./folderFind.ts";

// The folder tree in Browse: each folder's children are loaded once, when it is first opened, and kept while the
// browser is open. Opening again shows what was loaded; a folder whose listing failed shows its own error only.

export type Entry =
  | { status: "loading" }
  | { status: "ok"; folders: { name: string; path: string }[] }
  | { status: "error"; message: string };

// The folders from "/" down to path, nearest last: the chain that is opened so the path is visible.
export function ancestorsOf(path: string): string[] {
  const out = ["/"];
  let acc = "";
  for (const part of cleanPath(path).split("/").filter(Boolean)) {
    acc += "/" + part;
    out.push(acc);
  }
  return out;
}

export class FolderCache {
  private entries = new Map<string, Entry>();
  private list: ListFolders;
  private changed: () => void;

  constructor(list: ListFolders, changed: () => void) {
    this.list = list;
    this.changed = changed;
  }

  get(path: string): Entry | undefined {
    return this.entries.get(path);
  }

  // Starts the listing of path unless it is already loaded or loading.
  ensure(path: string): void {
    if (this.entries.has(path)) return;
    this.entries.set(path, { status: "loading" });
    this.list(path).then(
      (l) => {
        this.entries.set(path, { status: "ok", folders: l.folders });
        this.changed();
      },
      (e: unknown) => {
        this.entries.set(path, { status: "error", message: e instanceof Error ? e.message : String(e) });
        this.changed();
      },
    );
  }
}
