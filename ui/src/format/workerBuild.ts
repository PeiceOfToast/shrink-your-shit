import type { WorkerDetail } from "../api/types.ts";

// The line that says a worker runs a different build from the server. The server cannot order builds, so the words do
// not say "older": a newer worker is flagged too. null when the build matches or no build is known yet.
export function olderBuildLine(w: Pick<WorkerDetail, "version" | "serverVersion" | "olderBuild">): string | null {
  if (!w.olderBuild || w.version === null) return null;
  return `Not the server's version (${w.version}; server is ${w.serverVersion}): update this worker.`;
}
