import type { EncoderFamily, WorkerEncoder } from "../api/types.ts";

// Workers' encoder families, in words (contract: slices/15-rebuild/worker-encoders-api.md).

export const FAMILY_SHORT: Record<EncoderFamily, string> = {
  nvenc: "NVENC",
  qsv: "QSV",
  vaapi: "VA-API",
  amf: "AMF",
  cpu: "CPU",
};

// The slots that count: a failing family counts as 0 everywhere (the stepper, Save, the totals and the list), whatever
// the server kept for it. A failing family gets no jobs (contract: slices/15-rebuild/worker-encoders-api.md).
export function effectiveSlots(e: WorkerEncoder): number {
  return e.status === "failing" ? 0 : e.slots;
}

// The Worker page's starting rows: each family with its effective slots, in the server's order.
export function formEncoders(encoders: WorkerEncoder[]): { family: WorkerEncoder["family"]; slots: number }[] {
  return encoders.map((e) => ({ family: e.family, slots: effectiveSlots(e) }));
}

// The Workers list's column: the families with files at once, in preference order: "NVENC 2 · QSV 1", "CPU 1".
// "Off" when every family has 0 slots. "Not reported yet" before the worker has sent its families.
export function encoderSummary(encoders: WorkerEncoder[]): string {
  if (encoders.length === 0) return "Not reported yet";
  const on = encoders
    .filter((e) => effectiveSlots(e) > 0)
    .map((e) => `${FAMILY_SHORT[e.family]} ${effectiveSlots(e)}`);
  return on.length > 0 ? on.join(" · ") : "Off";
}

// The sum of the families' slots: the worker's "Files at once", read-only.
// The sum of the slots given (the form's rows, already effective).
export function totalSlots(encoders: { slots: number }[]): number {
  return encoders.reduce((n, e) => n + e.slots, 0);
}


// The list's "Files at once": a remote worker converts one file at a time, so it shows 1 when any family has slots and 0
// when all are off. This computer keeps the sum.
export function filesAtOnce(w: { local: boolean; encoders: WorkerEncoder[] }): number {
  const sum = w.encoders.reduce((n, e) => n + effectiveSlots(e), 0);
  return w.local ? sum : Math.min(sum, 1);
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
