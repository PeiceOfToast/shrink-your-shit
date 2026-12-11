import type { WorkerNow } from "../api/types.ts";
import { freeAbout } from "./time.ts";

// The Now column shows this many files; any more are counted in "+N more".
export const NOW_SHOWN = 2;

// The files the desktop Now column shows, and how many more run beyond them.
export function nowColumn(now: WorkerNow[]): { shown: WorkerNow[]; more: number } {
  return { shown: now.slice(0, NOW_SHOWN), more: Math.max(0, now.length - NOW_SHOWN) };
}

// The phone line's Now part: " · Now: <first file>", then " +N more" when others run too, then " · free in about 21 min"
// while the worker is busy until then. Empty when none run and no free time is known.
export function phoneNowText(now: WorkerNow[], busyUntil: string | null = null, nowMs = Date.now()): string {
  const free = freeAbout(busyUntil, nowMs);
  const freeText = free ? ` · ${free}` : "";
  if (now.length === 0) return freeText;
  const more = now.length > 1 ? ` +${now.length - 1} more` : "";
  return ` · Now: ${now[0].file}${more}${freeText}`;
}
