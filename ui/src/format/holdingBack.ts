import type { WorkerHoldingBack } from "../api/types.ts";

// The words that say why a worker takes no work, as the server wrote them. null when it takes work. The code is not
// turned into words here: a code this build does not know still shows its message.
export function holdingBackLine(h: WorkerHoldingBack | null | undefined): string | null {
  return h ? h.message : null;
}
