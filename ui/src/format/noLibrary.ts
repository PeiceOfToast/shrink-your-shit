import type { Worker } from "../api/types.ts";

// A remote worker with no library takes no work. The server says so in holdingBack (code no_libraries); the words
// below are what the mock shows and what the pages say around it. The server's own message is shown as it is.
export const NO_LIBRARIES_CODE = "no_libraries";
export const NO_LIBRARIES_MESSAGE = "Not taking work: no libraries yet.";

// Shown where a library has no folder on its worker: its files go over the wire, so the worker needs no share.
export const SEND_FILES_LINE = "This computer sends each file to the worker and gets the result back; the worker doesn't need your shares.";

// The worker's page, with its libraries section in view (WorkerPage reads ?libraries=1).
export const libraryPageHref = (workerId: string) => `/workers/${workerId}?libraries=1`;

// Libraries, but none has passed its folder test (#1075): the fix is a folder or Send files, not another library.
export const NO_USABLE_LIBRARIES_CODE = "no_usable_libraries";

// What the pages offer for a worker its libraries hold back: the button's words, and why it is idle (the Dashboard).
// null for any other reason, or none.
export function libraryHold(w: Pick<Worker, "holdingBack">): { button: string; why: string } | null {
  const code = w.holdingBack?.code;
  if (code === NO_LIBRARIES_CODE) return { button: "Add a library", why: "it has no libraries yet" };
  if (code === NO_USABLE_LIBRARIES_CODE) return { button: "Check its libraries", why: "none of its libraries has passed its folder test" };
  return null;
}

export const isNoLibraries = (w: Pick<Worker, "holdingBack">) => libraryHold(w) !== null;

// The Dashboard says so once, and only when files are waiting: an idle worker its libraries hold back is why they
// wait. Returns the first such worker (its name, why, the button's words and link), or null when the line should not show.
export function dashboardNoLibrary(waiting: number, workers: Pick<Worker, "id" | "name" | "holdingBack">[]) {
  if (waiting <= 0) return null;
  const w = workers.find(isNoLibraries);
  if (!w) return null;
  const hold = libraryHold(w)!;
  return { name: w.name, href: libraryPageHref(w.id), why: hold.why, link: hold.button };
}
