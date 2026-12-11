import type { BitrateLadder } from "../api/flowTypes.ts";
import type { GpuFamily } from "../api/types.ts";

// The order the families are named in, when more than one card is found. AMF is left out: the server has no AMF card
// encode (internal/encode/build.go returns ErrRungNotBuilt for it), so an AMD card's number would be a false promise.
const FAMILY_ORDER: GpuFamily[] = ["qsv", "nvenc", "vaapi"];
const FAMILY_NAMES: Record<GpuFamily, string> = { qsv: "Intel (QSV)", nvenc: "NVIDIA (NVENC)", vaapi: "VA-API", amf: "AMD (AMF)" };

// The Quality slider's number for one position, format, card family and picture size. All the numbers come from the
// ladder the server sends: slider crf, plus the format offset, plus the size's row shift, plus the card's offset for
// its family for HEVC on a card. A family the ladder has no offsets for, and the processor, get no card offset.
// Sizes the ladder does not name use the 1080p row, except a custom box with a width or height: the server picks the row
// nearest the height the picture gets inside the box (internal/flow/steps/video.go ladderRow), so this does too, for a
// widescreen (16:9) picture, the usual case (sweep-6014d0d P3).
// AV1 on a card is the number the server's qualityArgs writes: QSV reads HEVC's 1-51 scale, so the AV1 offset comes off
// and QSV's HEVC offset goes on; VA-API takes a 0-255 qindex (av1QIndex); NVENC keeps the 0-63 number.
export function qualityCrf(ladder: BitrateLadder, position: number, format: string, family: GpuFamily | null, size: string | null, box?: CustomBox): number {
  const fit = size === "custom" && box ? boxHeight(box) : null;
  const row = fit != null ? nearestRow(ladder, fit) : ladder.resolutionRow[size ?? "1080"] ?? "1080";
  const base = (ladder.slider.find((s) => s.position === position)?.crf ?? 0) + (ladder.crfOffset[format] ?? 0) + (ladder.rowCrfShift[row] ?? 0);
  const cardOffset = (f: GpuFamily) => ladder.cardOffsets[f]?.[String(position)] ?? 0;
  if (family && format === "hevc") return base + cardOffset(family);
  if (family === "qsv" && format === "av1") return base - (ladder.crfOffset.av1 ?? 0) + cardOffset("qsv");
  if (family === "vaapi" && format === "av1") return av1QIndex(base);
  return base;
}

// A custom size's box, as the workflow stores it; either side may be empty.
export type CustomBox = { width: number | null; height: number | null };

// The height a 16:9 picture gets when it is fitted inside the box, or null when the box has neither side.
export function boxHeight(box: CustomBox): number | null {
  const byWidth = box.width && box.width > 0 ? Math.round((box.width * 9) / 16) : null;
  const byHeight = box.height && box.height > 0 ? box.height : null;
  if (byWidth == null) return byHeight;
  return byHeight == null ? byWidth : Math.min(byWidth, byHeight);
}

// The ladder row nearest a height, as the server's resolutionRowHeight picks it: rows are the ladder's own ("sd" is
// 480), and a tie goes to the higher row.
function nearestRow(ladder: BitrateLadder, h: number): string {
  const rows = Object.keys(ladder.rowCrfShift).map((name) => ({ name, height: name === "sd" ? 480 : Number(name) }));
  rows.sort((a, b) => b.height - a.height);
  let best = rows[0];
  for (const r of rows.slice(1)) if (Math.abs(r.height - h) < Math.abs(best.height - h)) best = r;
  return best?.name ?? "1080";
}

// The 0-255 qindex av1_vaapi's -global_quality takes for the app's 0-63 AV1 number, as the server maps it (libaom's
// quantizer_to_qindex): 4 x n up to 61, 62 -> 249, 63 and over -> 255, and never below 1.
export function av1QIndex(n: number): number {
  if (n >= 63) return 255;
  if (n === 62) return 249;
  return Math.max(1, 4 * n);
}

// The scale a family's number is on when it is not the processor's, for the line to name it; empty otherwise.
function ownScale(format: string, family: GpuFamily): string {
  return format === "av1" && family === "vaapi" ? " (of 255)" : "";
}

// The distinct graphics-card families the workers have that the server encodes on, in a fixed order. Workers without a
// card, and AMD cards, add nothing.
export function cardFamilies(workers: { gpu: { family: GpuFamily } | null }[]): GpuFamily[] {
  const found = new Set(workers.flatMap((w) => (w.gpu ? [w.gpu.family] : [])));
  return FAMILY_ORDER.filter((f) => found.has(f));
}

// The one-line meaning of a Quality setting. `families` are the card families to show a number for: pass none when
// the card is not used. Each family gets its own number for HEVC and AV1; H.264 uses the processor CRF.
// `size` is the picture size the number is for (null = 1080p, the default).
export function qualityMeaning(ladder: BitrateLadder, value: number, format: string, families: GpuFamily[], size: string | null, box?: CustomBox): string {
  const fit = size === "custom" && box ? boxHeight(box) : null;
  // An empty custom box scales nothing, so the server uses the source's own size: the same words as no size (review2-1115-cef6119).
  const bySource = "at 1080p (one lower at 720p and below, one higher at 2160p)";
  const where = size == null || (size === "custom" && fit == null) ? bySource : size === "custom" ? "at the custom size, for a 16:9 picture that fills it (a smaller picture isn't enlarged, so it gets the number for its size)" : `for ${size}p`;
  const crf = qualityCrf(ladder, value, format, null, size, box);
  if ((format === "hevc" || format === "av1") && families.length > 0) {
    const numbers = families.map((f) => `${FAMILY_NAMES[f]} ${qualityCrf(ladder, value, format, f, size, box)}${ownScale(format, f)}`).join(", ");
    return `The encoder gets ${crf} ${where}, or its own number on a graphics card: ${numbers}. For the encoder, a lower number means a better picture and a bigger file.`;
  }
  // Plain words for a non-technical reader: no "CRF" or "processor" (sweep-6014d0d P2-3). The number is still the CRF.
  // Not called a "quality" number: the row's label already shows the slider's Quality, which runs the other way (review2-1115).
  return `The encoder gets ${crf} ${where}. For the encoder, a lower number means a better picture and a bigger file.`;
}
