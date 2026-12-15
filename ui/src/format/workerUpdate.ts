import type { Worker } from "../api/types.ts";

// The line under a worker's row and on its page while the server moves it to its build. null when there is nothing to do.
// The error is the server's plain sentence ("This server has no build for darwin/arm64.").
export function workerUpdateLine(w: Pick<Worker, "update">): string | null {
  const u = w.update;
  if (!u) return null;
  if (u.state === "waiting") return `Will update to ${u.to} after its job`;
  if (u.state === "updating") return `Updating to ${u.to}…`;
  return u.error ? `Update failed: ${u.error}` : "Update failed.";
}
