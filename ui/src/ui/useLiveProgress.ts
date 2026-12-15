// A running job's latest live progress frame, or undefined until one arrives. The pages read it over the overview's copy.
import { useSyncExternalStore } from "react";
import { liveProgress, subscribeLiveProgress } from "../api/progressLive.ts";

export function useLiveProgress(jobId: string) {
  return useSyncExternalStore(subscribeLiveProgress, () => liveProgress(jobId));
}
