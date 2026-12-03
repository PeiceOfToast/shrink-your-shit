import type { Library } from "../api/types.ts";
import { formatPct } from "../api/format.ts";
import { pctShown } from "../format/job.ts";

// The status pill text and tone for a library (the same words as draft B's table). Shared by Dashboard and Libraries.
export function libraryStatus(l: Library): { kind: string; label: string } {
  switch (l.status) {
    case "watching":
      return { kind: "ok", label: "Watching" };
    case "scanning":
      // No percent until the scan reports one above 0: the word alone, never "0 %" (the same rule as progressPill).
      return { kind: "run", label: l.scanPct != null && pctShown(l.scanPct) > 0 ? `Scanning · ${formatPct(pctShown(l.scanPct))}` : "Scanning" };
    case "paused":
      return { kind: "warn", label: "Paused" };
    case "share_down":
      return { kind: "warn", label: "Share not connected" };
    case "needs_workflow":
      return { kind: "warn", label: "Needs a workflow" };
  }
}
