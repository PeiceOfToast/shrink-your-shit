// The live progress frames (kind "progress" on the global stream): the latest per running job. The shell's stream fills
// it, and a converting card reads its job's latest frame over the overview's copy. Only the last frame is kept.
import type { ProgressFrame } from "./types.ts";

const latest = new Map<string, ProgressFrame>();
const subs = new Set<() => void>();

// The frame's data, checked: a job id and a finite pct. Anything else is dropped (null), not shown.
export function parseProgressFrame(data: unknown): ProgressFrame | null {
  if (!data || typeof data !== "object") return null;
  const d = data as Partial<ProgressFrame>;
  if (typeof d.jobId !== "string" || typeof d.pct !== "number" || !Number.isFinite(d.pct)) return null;
  return {
    jobId: d.jobId,
    step: d.step ?? null,
    pct: d.pct,
    speed: d.speed ?? null,
    etaMs: d.etaMs ?? null,
    fps: d.fps ?? null,
    encoder: d.encoder ?? null,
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

export function resetLiveProgress(): void {
  latest.clear();
}
