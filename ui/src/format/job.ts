import type { Job, JobOriginal, JobsActionDone, JobStepRef } from "../api/types.ts";
import { dayOf, doneAbout, timeLeft } from "./time.ts";

// A percent for the screen: a whole number from 0 to 100.
export function pctShown(pct: number): number {
  return Math.min(100, Math.max(0, Math.round(pct)));
}

// The converting card's pill. A job with no real percent yet says where it is in words: never "0%" while it runs.
export function progressPill(j: { state: string; step: JobStepRef | null; progress: { pct: number } | null }): string {
  const shown = j.progress ? pctShown(j.progress.pct) : 0;
  if (shown > 0) return `${j.step?.name ?? "Converting"} · ${shown}%`;
  if (j.step) return `Starting ${j.step.name}`;
  return j.state === "waiting" ? "Waiting for a worker" : "Checking the file";
}

// "Pass 1 of 2" during a two-pass encode; null for one pass (the server sends pass and passes only for two).
export function passText(p: { pass?: number; passes?: number } | null | undefined): string | null {
  return p?.pass && p.passes && p.passes > 1 ? `Pass ${p.pass} of ${p.passes}` : null;
}

// "Pass 1 of 2 · 4 min left (done about 14:24) · Intel Quick Sync": the pass of a two-pass encode, the time left, then the encoder. Frames per second and the speed
// multiple are encoder numbers, so the dashboard leaves them out. Each part is left out while it is unknown; null when none is known.
export function progressLine(
  p: { etaMs?: number | null; pass?: number; passes?: number } | null,
  encoder: string | null | undefined,
  now = Date.now(),
): string | null {
  const parts: string[] = [];
  const pass = passText(p);
  if (pass) parts.push(pass);
  const left = timeLeft(p?.etaMs ?? null);
  const done = doneAbout(p?.etaMs ?? null, now);
  if (left) parts.push(done ? `${left} (${done})` : left);
  if (encoder) parts.push(encoder);
  return parts.length ? parts.join(" · ") : null;
}

// The Progress column of the job list: the whole percent, or a dash until there is a real one.
export function progressCell(p: { pct: number } | null): string {
  const shown = p ? pctShown(p.pct) : 0;
  return shown > 0 ? `${shown} %` : "—";
}

// Text the job list and panels build from a job's structured fields. The server sends names and numbers only.

// The one size rule, the server's (internal/sizes/sizes.go Bytes): base 1000, one decimal, rounded half up. The unit is
// chosen on the rounded value, so 999,950 B reads "1.0 MB", not "1000.0 KB". Under 1 KB, whole bytes. Sizes in bytes.
const UNITS: [number, string][] = [[1e9, "GB"], [1e6, "MB"], [1e3, "KB"]];
// Half up to one decimal, explicitly (toFixed(1) rounds 1.25 down on some values).
const oneDecimal = (n: number) => Math.floor(n * 10 + 0.5) / 10;
export function sizeText(bytes: number): string {
  const b = Math.round(bytes);
  if (b < 1e3) return `${b} B`;
  let i = UNITS.findIndex(([base]) => b >= base);
  let v = oneDecimal(b / UNITS[i][0]);
  if (v >= 1000 && i > 0) {
    i -= 1;
    v = oneDecimal(b / UNITS[i][0]);
  }
  return `${v.toFixed(1)} ${UNITS[i][1]}`;
}

// "Converting video · step 3 of 5"; "Waiting for a worker" while queued; "—" otherwise.
export function jobStepText(job: Job): string {
  if (job.step) return `${job.step.name} · step ${job.step.index} of ${job.step.count}`;
  return job.state === "waiting" ? "Waiting for a worker" : "—";
}

// The line for a job whose swap was put back: the original is in place, and no saving is counted for the job.
export const PUT_BACK_TEXT = "Put back: the original is in place, the converted file was removed";

// "was 1.3 GB → 340 MB, undone": the sizes a put-back job keeps, shown as undone (they are not a saving).
export function putBackSizesText(before: number, after: number | null): string {
  return `was ${sizeText(before)} → ${after != null ? sizeText(after) : "—"}, undone`;
}

// The job page's size bar: the share of the original that the new file takes. A put-back job has no saving, so its bar
// is full and neutral and its label says the sizes are undone (never a green "smaller" bar).
export function sizeBar(before: number, after: number | null, putBack: boolean, replacedBigger = false, leftInPlace = false): { ratio: number; label: string; undone: boolean } {
  if (putBack) {
    return { ratio: 1, undone: true, label: `Put back: was ${sizeText(before)}, ${after != null ? sizeText(after) : "—"} undone` };
  }
  if (replacedBigger) {
    // A replace-anyway job kept a bigger file: no saving, so the same full neutral bar, labelled with the growth. When this
    // run replaced nothing (the original is still on disk), the label says so rather than "Replaced".
    const lead = leftInPlace ? "Original left in place" : "Replaced";
    return { ratio: 1, undone: true, label: after != null ? `${lead}: the new file is ${sizeText(after - before)} bigger` : `${lead}: the new file is bigger` };
  }
  const ratio = after != null && before > 0 ? Math.max(0, Math.min(1, after / before)) : 0;
  return { ratio, undone: false, label: `Size ${sizeText(before)} before, ${after != null ? sizeText(after) : "not yet"} after` };
}

// The job line for a file replaced although it came out bigger (the user chose it). Calm, and it names the real growth.
export function replacedBiggerText(before: number, after: number | null): string {
  if (after == null) return "Replaced (you chose to replace anyway)";
  return `Replaced; the new file is ${sizeText(after - before)} bigger (you chose to replace anyway)`;
}

// "41% smaller · 5.9 GB freed", "8% bigger · original kept", "about 18 GB saving" while running,
// the one-line reason for a failure. "—" when there is nothing to say yet.
export function jobResultText(job: Job): string {
  if (job.putBack) return PUT_BACK_TEXT;
  const r = job.result;
  const warn = r.warnings > 0 ? ` · ${r.warnings} warning${r.warnings === 1 ? "" : "s"}` : "";
  switch (r.outcome) {
    case "smaller": {
      const freed = r.sizeBefore - (r.sizeAfter ?? r.sizeBefore);
      const pct = Math.round((freed / r.sizeBefore) * 100);
      // Saved next to the original or in another folder: the original is still there, so nothing was freed.
      if (r.originalLeftInPlace) return `${pct}% smaller · original left in place${warn}`;
      return `${pct}% smaller · ${sizeText(freed)} freed${warn}`;
    }
    case "bigger_kept": {
      // The size is compared only when the new file is bigger (the size rule kept it). A check that kept the original
      // (playback, picture, ...) has no size to compare: its reason says why. As the server's done line: the same size
      // says so, and a growth that rounds to 0% says under 1% rather than "0% bigger".
      if (r.sizeAfter != null && r.sizeBefore > 0 && r.sizeAfter === r.sizeBefore) return `Same size · original kept${warn}`;
      if (r.sizeAfter != null && r.sizeBefore > 0 && r.sizeAfter > r.sizeBefore) {
        // Multiplied before dividing, as the server does, so both round a half the same way (4 GB -> 6.3 GB is 58%).
        const pct = Math.round(((r.sizeAfter - r.sizeBefore) * 100) / r.sizeBefore);
        return `${pct === 0 ? "Less than 1%" : `${pct}%`} bigger · original kept${warn}`;
      }
      // A check kept the original: say so, then the reason (the user can tell nothing was converted).
      return r.reason ? `Original kept · ${r.reason}${warn}` : `Original kept${warn}`;
    }
    case "bigger_replaced":
      // As the server's done line: a run that replaced nothing says the original is left in place, not "Replaced".
      if (r.originalLeftInPlace) {
        if (r.sizeAfter != null && r.sizeBefore > 0 && r.sizeAfter > r.sizeBefore) {
          return `${Math.round(((r.sizeAfter - r.sizeBefore) * 100) / r.sizeBefore)}% bigger · original left in place${warn}`;
        }
        return `Bigger · original left in place${warn}`;
      }
      return replacedBiggerText(r.sizeBefore, r.sizeAfter);
    case "skipped":
      return `${r.reason ?? "Skipped"}${warn}`;
    case "failed":
      return `${r.reason ?? "Failed"}${warn}`;
    default:
      // A running job's estimate; otherwise the server's reason (a skipped, failed or waiting job has no outcome, but a reason).
      // A running job never shows a reason: its estimate, or a dash until there is one.
      if (job.state === "running") return r.sizeAfter != null ? `about ${sizeText(r.sizeBefore - r.sizeAfter)} saving` : "—";
      return r.reason ? `${r.reason}${warn}` : "—";
  }
}

export function jobResultTone(job: Job): "ok" | "bad" | "" {
  if (job.putBack) return "";
  return job.result.outcome === "smaller" ? "ok" : job.result.outcome === "failed" || job.state === "failed" ? "bad" : "";
}

// The converting card's line: "Converting video · step 3 of 5 · about 18 GB saving".
export function jobHint(job: Job): string {
  const result = job.state === "running" ? jobResultText(job) : "—";
  return [jobStepText(job), result === "—" ? "" : result].filter(Boolean).join(" · ");
}

// The Summary's "Original" line, from the server's {action, until}.
export function originalText(o: JobOriginal): string {
  switch (o.action) {
    case "not_yet":
      return "Not touched yet";
    case "not_touched":
      return "Left where it was";
    case "trashed":
      return o.until ? `In the trash until ${dayOf(o.until)}` : "In the trash";
    case "deleted":
      return "Deleted";
    case "restored":
      return PUT_BACK_TEXT;
    default: {
      const unknown: never = o.action;
      throw new Error(`Unknown original action: ${unknown}`);
    }
  }
}

// The line after a job action: the server answers 200 even when it refuses an id, so a refusal's own sentence
// is shown instead of the success text.
export function jobActionText(r: JobsActionDone, done: string): string {
  return r.refused[0]?.message ?? done;
}
