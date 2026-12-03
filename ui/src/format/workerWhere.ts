import type { Worker } from "../api/types.ts";

// The line under a worker's name: "this computer", or the machine's hostname and address. The server names a joined
// worker Worker-NNN (#1073), so the hostname is what tells the machines apart.
export function workerWhere(w: Pick<Worker, "local" | "hostname" | "address">): string {
  if (w.local) return "this computer";
  return [w.hostname, w.address].filter((x) => x && x.trim()).join(" · ");
}
