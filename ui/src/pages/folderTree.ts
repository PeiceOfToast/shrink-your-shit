import type { FolderListing } from "../api/types.ts";
import type { ListFolders } from "./folderFind.ts";

// The folder tree in Browse: each folder's children are loaded once, when it is first opened, and kept while the
// browser is open. A folder whose listing failed shows its error and tries again when it is opened again.

export type Entry =
  | { status: "loading" }
  | { status: "ok"; folders: { name: string; path: string }[] }
  | { status: "error"; message: string };

// The top folder and the path down to f, top first, read from the server's own parent links, so it is right for
// any server (Windows drives included). A parent that can't be read ends the chain there.
export async function ancestorChain(f: FolderListing, list: ListFolders): Promise<string[]> {
  const chain = [f.path];
  let cur = f;
  for (let i = 0; i < 64 && cur.parent; i++) {
    try {
      cur = await list(cur.parent);
    } catch {
      break;
    }
    chain.unshift(cur.path);
  }
  return chain;
}

// Where the tree opens when the start folder's lookup resolves. The lookup never moves what the person has already
// done: a selection they made stays, and so does the tree they opened (USER bug 12-03 class: a slow listing reverting
// "Use this folder" to the start folder).
export function startPick(now: { selected: string | null; acted: boolean }, at: string, chain: string[]): { selected: string; opened: string[] | null } {
  return { selected: now.selected ?? at, opened: now.acted ? null : chain };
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

  // Starts the listing of path unless it is loaded or loading. A failed listing is listed again.
  ensure(path: string): void {
    const have = this.entries.get(path);
    if (have && have.status !== "error") return;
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
