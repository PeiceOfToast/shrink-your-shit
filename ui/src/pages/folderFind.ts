import { ApiError } from "../api/errors.ts";
import type { FolderListing } from "../api/types.ts";

// Finding a folder that was typed but isn't there: the nearest folder that is, and a case-only fix for the spelling.
// Paths are the server's "/" paths. No Windows drive letters are handled here: a typed path like that finds no ancestor.

export type ListFolders = (path: string) => Promise<FolderListing>;

// Both separators: the server runs on Windows too. A drive root keeps its backslash ("D:\\").
export function cleanPath(p: string): string {
  const t = p.trim();
  if (/^[A-Za-z]:[\\/]*$/.test(t)) return t.slice(0, 2) + "\\";
  return t.replace(/[\\/]+$/, "") || "/";
}

function parentOf(p: string): string | null {
  if (p === "/" || /^[A-Za-z]:\\$/.test(p)) return null;
  const i = Math.max(p.lastIndexOf("/"), p.lastIndexOf("\\"));
  if (i < 0) return null;
  const up = p.slice(0, i);
  if (up === "") return "/";
  if (/^[A-Za-z]:$/.test(up)) return up + "\\";
  return up;
}

// The listing of the nearest folder that exists: the path itself, else its nearest parent that lists. Only a folder
// the server says is not there (not_found) sends the search to its parent. Any other failure, such as an unreachable
// share, is not evidence that the folder is missing, so it gives no answer rather than a parent.
export async function nearestFolder(path: string, list: ListFolders): Promise<FolderListing | null> {
  let p: string | null = cleanPath(path);
  while (p !== null) {
    try {
      return await list(p);
    } catch (e) {
      if (!(e instanceof ApiError && e.code === "not_found")) return null;
      p = parentOf(p);
    }
  }
  return null;
}

// "Did you mean …?" for a typed folder that isn't there. Offered only when the folder's nearest existing ancestor
// is found and every missing segment matches exactly one folder, ignoring case. A typo like "shrint" gets no
// suggestion. Returns the server's path of that folder, or null.
export async function suggestFolder(typed: string, list: ListFolders): Promise<string | null> {
  const want = cleanPath(typed);
  const found = await nearestFolder(want, list);
  if (!found) return null;
  const base = found.path === "/" ? "" : found.path;
  if (want === found.path || !want.startsWith(base + "/")) return null;
  const missing = want.slice(base.length).split("/").filter(Boolean);
  if (missing.length === 0) return null;

  let here = found;
  for (let i = 0; i < missing.length; i++) {
    const seg = missing[i].toLowerCase();
    const hits = here.folders.filter((f) => f.name.toLowerCase() === seg);
    if (hits.length !== 1) return null;
    if (i === missing.length - 1) return hits[0].path;
    try {
      here = await list(hits[0].path);
    } catch {
      return null;
    }
  }
  return null;
}

// The line Browse shows when the typed folder isn't there and it opens at the nearest one that is.
export function missingNote(typed: string, ancestor: string): string {
  return `No folder at ${cleanPath(typed)}; showing ${ancestor}`;
}
