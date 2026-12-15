import { formatCount } from "../api/format.ts";

export interface PreviewSkip {
  reason: string;
  count: number;
}

// One line per skip entry, in words, for the library panel under "would be converted". The reason is the server's stable
// code. A code this build does not know still shows, as "skipped (<code>)", so a new code never breaks the page.
export function previewSkipLine(s: PreviewSkip): string {
  const n = formatCount(s.count);
  const one = s.count === 1;
  switch (s.reason) {
    case "plan_failed":
      return `${n} can't be converted with this workflow (for example, the result would have the same name as the original)`;
    case "nothing_to_do":
      return `${n} ${one ? "already matches" : "already match"} this workflow`;
    case "unknown":
      return `${n} ${one ? "hasn't" : "haven't"} been checked yet`;
    case "workflow_missing":
      return "This workflow has no published version yet";
    default:
      return `${n} skipped (${s.reason})`;
  }
}

// The lines in the server's order. Nothing when nothing is skipped.
export function previewSkipLines(skipped: PreviewSkip[] | undefined): string[] {
  return (skipped ?? []).map(previewSkipLine);
}
