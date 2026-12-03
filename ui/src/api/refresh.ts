// One refresh for every open page: a live event (or a resync) asks each mounted useApi to load again. No page changes.
// A load names the views it shows (useApi's views). A frame refreshes the loads whose views it names; a load that names
// no views refreshes on every frame, as before. A resync refreshes every load that doesn't opt out (resync: false).
type Listener = { cb: () => void; views?: readonly string[]; resync: boolean };
const listeners = new Set<Listener>();

export function onRefresh(cb: () => void, views?: readonly string[], resync = true): () => void {
  const l: Listener = { cb, views, resync };
  listeners.add(l);
  return () => listeners.delete(l);
}

// The loads that show one of the views (or that name no views at all).
export function refreshViews(views: readonly string[]): void {
  listeners.forEach((l) => {
    if (!l.views || l.views.some((v) => views.includes(v))) l.cb();
  });
}

// useApi keys its views as one string (joined by |). undefined = every frame (no views named); [] = no frame at all.
export function viewsFromKey(key: string | undefined): string[] | undefined {
  if (key === undefined) return undefined;
  return key === "" ? [] : key.split("|");
}

export function refreshAll(): void {
  listeners.forEach((l) => {
    if (l.resync) l.cb();
  });
}
