import type { Worker } from "../api/types.ts";

// A remote worker with no library takes no work. The server says so in holdingBack (code no_libraries); the words
// below are what the mock shows and what the pages say around it. The server's own message is shown as it is.
export const NO_LIBRARIES_CODE = "no_libraries";
export const NO_LIBRARIES_MESSAGE = "Not taking work: no libraries yet.";

// Shown where a library has no folder on its worker: its files go over the wire, so the worker needs no share.
export const SEND_FILES_LINE = "This computer sends each file to the worker and gets the result back; the worker doesn't need your shares.";

// The worker's page, with its libraries section in view (WorkerPage reads ?libraries=1).
export const libraryPageHref = (workerId: string) => `/workers/${workerId}?libraries=1`;

export const isNoLibraries = (w: Pick<Worker, "holdingBack">) => w.holdingBack?.code === NO_LIBRARIES_CODE;

// The Dashboard says so once, and only when files are waiting: an idle worker with no library is why they wait.
// Returns the first such worker (its name and link), or null when the line should not show.
export function dashboardNoLibrary(waiting: number, workers: Pick<Worker, "id" | "name" | "holdingBack">[]) {
  if (waiting <= 0) return null;
  const w = workers.find(isNoLibraries);
  return w ? { name: w.name, href: libraryPageHref(w.id) } : null;
}
