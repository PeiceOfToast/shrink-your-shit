// The Jobs list's columns the reader can hide. File is always shown, so it is not here.
// The choice is kept in this browser; a bad or missing value means every column shows.

export type JobColumnKey = "status" | "step" | "progress" | "when" | "result";

export const OPTIONAL_COLUMNS: { key: JobColumnKey; label: string }[] = [
  { key: "status", label: "Status" },
  { key: "step", label: "Step" },
  { key: "progress", label: "Progress" },
  { key: "when", label: "When" },
  { key: "result", label: "Result" },
];

const STORAGE_KEY = "syp-jobs-hidden-columns";
const KEYS = OPTIONAL_COLUMNS.map((c) => c.key);

// Only known column names count; anything else in a stored value is dropped.
export function parseHiddenColumns(raw: string | null): JobColumnKey[] {
  if (!raw) return [];
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return [];
  }
  if (!Array.isArray(value)) return [];
  return KEYS.filter((k) => value.includes(k));
}

export function readHiddenColumns(): JobColumnKey[] {
  try {
    return parseHiddenColumns(localStorage.getItem(STORAGE_KEY));
  } catch {
    return [];
  }
}

export function saveHiddenColumns(hidden: readonly JobColumnKey[]): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(KEYS.filter((k) => hidden.includes(k))));
  } catch {
    // Storage blocked (private window): the choice lasts until the page is left.
  }
}
