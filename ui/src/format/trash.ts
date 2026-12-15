import type { TrashItem } from "../api/types.ts";
import { sizeText } from "./job.ts";
import { ago } from "./time.ts";

// The put-back confirm. With the journal's sizes it names the file and both sizes; without a journal row (no jobId)
// it keeps the plain confirm.
export function putBackConfirmText(item: TrashItem): string {
  if (item.jobId == null || item.beforeBytes == null || item.afterBytes == null) {
    return `Put back the original of ${item.file}? The converted file is removed.`;
  }
  const converted = item.convertedAt ? ` Converted ${ago(item.convertedAt)}.` : "";
  return `Put back ${item.file}? The original (${sizeText(item.beforeBytes)}) comes back and the converted file (${sizeText(item.afterBytes)}) is deleted.${converted}`;
}
