import { formatCount, formatGB } from "../api/format.ts";
import type { DaySeries } from "../api/types.ts";
import { dayName } from "./time.ts";

// The tooltip for one day of a dashboard chart: its date, then one line per number. A colour swatch goes beside a
// row when the row has a series colour.
export interface DayTipRow {
  color?: string;
  text: string;
}
export interface DayTip {
  title: string;
  rows: DayTipRow[];
}

const NO_DATA: DayTip["rows"] = [{ text: "No data" }];

// Space saved: freed and in-trash GB. A day whose freed total went down reads as "bigger that day", as the chart did.
export function savedTip(d: DaySeries): DayTip {
  const title = dayName(d.day);
  if (d.freedBytes == null && d.trashBytes == null) return { title, rows: NO_DATA };
  const rows: DayTipRow[] = [];
  if (d.freedBytes != null && d.freedBytes < 0) {
    rows.push({ color: "ok", text: `${formatGB(-d.freedBytes / 1e9)} bigger that day` });
  } else {
    rows.push({ color: "ok", text: `Freed: ${d.freedBytes == null ? "no data" : formatGB(d.freedBytes / 1e9)}` });
  }
  rows.push({ color: "trash", text: `In the trash: ${d.trashBytes == null ? "no data" : formatGB(d.trashBytes / 1e9)}` });
  return { title, rows };
}

// Files: done, skipped and failed jobs that day.
export function filesTip(d: DaySeries): DayTip {
  const title = dayName(d.day);
  if (d.done == null && d.skipped == null && d.failed == null) return { title, rows: NO_DATA };
  const count = (n: number | null) => (n == null ? "no data" : formatCount(n));
  return {
    title,
    rows: [
      { color: "ok", text: `Done: ${count(d.done)}` },
      { color: "text2", text: `Skipped: ${count(d.skipped)}` },
      { color: "bad", text: `Failed: ${count(d.failed)}` },
    ],
  };
}
