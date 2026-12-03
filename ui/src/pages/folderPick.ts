import type { FolderListing } from "../api/types.ts";

// The folder the browser is on. While the listing for the folder just opened is loading, useApi still holds the last
// listing (the parent): it is not this folder's, so the folder that was opened is the one shown and picked, and the
// last listing's folders and Up are hidden. Once it has loaded, the server's spelling of the path is used.
// (USER bug 12-03: on a slow share, "Use this folder" right after opening a folder picked /mnt/Videos, the parent.)
export function currentListing(cur: string, dir: { loading: boolean; data?: FolderListing }): { path: string; listing: FolderListing | null } {
  if (dir.loading || !dir.data) return { path: cur, listing: null };
  return { path: dir.data.path, listing: dir.data };
}
