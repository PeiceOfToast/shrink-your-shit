// The live progress frames (kind "progress" on the global stream): the latest per running job. The shell's stream fills
// it, and a converting card reads its job's latest frame over the overview's copy. Only the last frame is kept.
import type { JobStepRef, ProgressFrame } from "./types.ts";

const latest = new Map<string, ProgressFrame>();
const subs = new Set<() => void>();

const finiteOrNull = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) ? v : null);
const wholeOrUndefined = (v: unknown): number | undefined => (typeof v === "number" && Number.isInteger(v) && v > 0 ? v : undefined);
// Both keys or neither: a two-pass frame has a whole pass and passes, a one-pass frame has none.
const twoPass = (pass: unknown, passes: unknown): { pass?: number; passes?: number } => {
  const a = wholeOrUndefined(pass);
  const b = wholeOrUndefined(passes);
  return a && b ? { pass: a, passes: b } : {};
};
const stringOrNull = (v: unknown): string | null => (typeof v === "string" ? v : null);
const stepOrNull = (v: unknown): JobStepRef | null => {
  if (!v || typeof v !== "object") return null;
  const s = v as Partial<JobStepRef>;
  if (finiteOrNull(s.index) === null || finiteOrNull(s.count) === null || typeof s.name !== "string") return null;
  return { index: s.index!, count: s.count!, name: s.name };
};

// The frame's data, checked: a job id and a finite pct are required (else the frame is dropped). Any other field that is
// not the right kind becomes null for that field alone, so a bad speed never reaches the screen's arithmetic. pass and
// passes come only during a two-pass encode; a missing or bad one is left out.
export function parseProgressFrame(data: unknown): ProgressFrame | null {
  if (!data || typeof data !== "object") return null;
  const d = data as Record<string, unknown>;
  const pct = finiteOrNull(d.pct);
  if (typeof d.jobId !== "string" || pct === null) return null;
  return {
    jobId: d.jobId,
    step: stepOrNull(d.step),
    pct,
    speed: finiteOrNull(d.speed),
    etaMs: finiteOrNull(d.etaMs),
    fps: finiteOrNull(d.fps),
    encoder: stringOrNull(d.encoder),
    ...twoPass(d.pass, d.passes),
  };
}

export function setLiveProgress(f: ProgressFrame): void {
  latest.set(f.jobId, f);
  for (const fn of subs) fn();
}

export function liveProgress(jobId: string): ProgressFrame | undefined {
  return latest.get(jobId);
}

export function subscribeLiveProgress(fn: () => void): () => void {
  subs.add(fn);
  return () => {
    subs.delete(fn);
  };
}

// Clears every entry and tells the subscribers, so a card showing one drops it at once. An empty store tells no one.
export function resetLiveProgress(): void {
  if (!latest.size) return;
  latest.clear();
  for (const fn of subs) fn();
}

// A job.* frame's job, from its data (the server's log line carries jobId, a string or null).
export function jobIdOf(data: unknown): string | null {
  if (!data || typeof data !== "object") return null;
  const id = (data as { jobId?: unknown }).jobId;
  return typeof id === "string" ? id : null;
}

// A job's entry is dropped when a job.* frame for it arrives (it ended, or a retry or a new attempt began): the last
// frame of an earlier attempt is never shown again.
export function clearLiveProgress(jobId: string): void {
  if (latest.delete(jobId)) for (const fn of subs) fn();
}

// Live progress is read only while its job runs; a job that is not running shows its own copy (or none).
export function liveWhileRunning(state: string, live: ProgressFrame | undefined): ProgressFrame | undefined {
  return state === "running" ? live : undefined;
}
