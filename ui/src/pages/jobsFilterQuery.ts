// The Jobs list's filters: the query the page keeps in its URL. Plain TS, so the node tests can read it.
import type { JobState } from "../api/types.ts";

// Kept in the URL so a reload, a tab change and the job panel's ‹ › all see the same list.
export type Filters = { library: string; workflow: string; worker: string; from: string; to: string };
const FILTER_KEYS = ["library", "workflow", "worker", "from", "to"] as const;

// The list's query string: state (when not all) and every filter that is set. Empty when there is nothing to keep.
export function listQuery(state: JobState | "all", f: Filters): string {
  const p = new URLSearchParams();
  if (state !== "all") p.set("state", state);
  for (const k of FILTER_KEYS) if (f[k]) p.set(k, f[k]);
  const s = p.toString();
  return s ? `?${s}` : "";
}

