import type { WorkerNow } from "../api/types.ts";

// The Now column shows this many files; any more are counted in "+N more".
export const NOW_SHOWN = 2;

// The files the desktop Now column shows, and how many more run beyond them.
export function nowColumn(now: WorkerNow[]): { shown: WorkerNow[]; more: number } {
  return { shown: now.slice(0, NOW_SHOWN), more: Math.max(0, now.length - NOW_SHOWN) };
}

// The phone line's Now part: " · Now: <first file>", then " +N more" when others run too. Empty when none run.
export function phoneNowText(now: WorkerNow[]): string {
  if (now.length === 0) return "";
  const more = now.length > 1 ? ` +${now.length - 1} more` : "";
  return ` · Now: ${now[0].file}${more}`;
}
