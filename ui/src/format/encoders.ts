import type { EncoderFamily, WorkerEncoder } from "../api/types.ts";

// Workers' encoder families, in words (contract: slices/15-rebuild/worker-encoders-api.md).

export const FAMILY_SHORT: Record<EncoderFamily, string> = {
  nvenc: "NVENC",
  qsv: "QSV",
  vaapi: "VA-API",
  amf: "AMF",
  cpu: "CPU",
};

// The Workers list's column: the families with files at once, in preference order: "NVENC 2 · QSV 1", "CPU 1".
// "Off" when every family has 0 slots. "Not reported yet" before the worker has sent its families.
export function encoderSummary(encoders: WorkerEncoder[]): string {
  if (encoders.length === 0) return "Not reported yet";
  const on = encoders.filter((e) => e.slots > 0).map((e) => `${FAMILY_SHORT[e.family]} ${e.slots}`);
  return on.length > 0 ? on.join(" · ") : "Off";
}

// The sum of the families' slots: the worker's "Files at once", read-only.
export function totalSlots(encoders: { slots: number }[]): number {
  return encoders.reduce((n, e) => n + e.slots, 0);
}

// The list's "Files at once": a remote worker converts one file at a time, so it shows 1 when any family has slots and 0
// when all are off. This computer keeps the sum.
export function filesAtOnce(w: { local: boolean; slots: number }): number {
  return w.local ? w.slots : Math.min(w.slots, 1);
}

// A codec's short name for the quiet line: "HEVC ✓ · H.264 ✗ · AV1 ✓". Unknown names show as the server sent them.
export function codecLabel(name: string): string {
  if (/hevc|x265/.test(name)) return "HEVC";
  if (/h264|x264/.test(name)) return "H.264";
  if (/av1/.test(name)) return "AV1";
  return name;
}

// Status in words with an icon, so colour is never the only sign.
export function statusWords(status: WorkerEncoder["status"]): { icon: string; text: string } {
  if (status === "ok") return { icon: "✓", text: "Works" };
  if (status === "failing") return { icon: "✗", text: "Failing" };
  return { icon: "○", text: "Not tested" };
}
