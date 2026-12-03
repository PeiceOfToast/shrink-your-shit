// Waiting for a worker's encoder test. The test answers a run id, and the worker then carries that run in its test state
// (Worker.test in types.ts, workshop #904). The page reads the worker again until this run has finished.
import type { Worker } from "../api/types.ts";

export interface PollOptions {
  tries: number;
  delayMs: number;
  sleep: (ms: number) => Promise<void>;
}

// True when the worker's test is this run and has finished. Null (never run, always for a remote worker) is not finished.
export function testFinished(worker: { test: Worker["test"] } | null | undefined, runId: string): boolean {
  const t = worker?.test;
  return Boolean(t && t.runId === runId && !t.running);
}

// The sentence once a run the page stopped waiting for has finished (the worker row is read again on worker.changed),
// or null while it still runs. A worker that went offline mid-test ends its run without a result.
export function lateTestMessage(worker: { test: Worker["test"]; state?: string; name?: string } | null | undefined, runId: string): string | null {
  if (!testFinished(worker, runId)) return null;
  // The server says only that the run ended, not whether before or after the machine left: say what is known.
  if (worker?.state === "offline") return `The test ended without a result: ${worker.name || "this worker"} is offline.`;
  return "Test finished. The encoder list is updated.";
}

// Checks until done() is true, once per delay, for at most `tries` checks.
export async function waitUntil(done: () => Promise<boolean>, opts: PollOptions): Promise<boolean> {
  for (let i = 0; i < opts.tries; i++) {
    await opts.sleep(opts.delayMs);
    if (await done()) return true;
  }
  return false;
}

// A refused test. encoder_test_unavailable means this machine has no encoder detector, and update_worker (426) means the
// paired machine is too old to test: the button stays off until the page reloads. worker_busy (the startup pass, no run to
// join) leaves it on to try again. Anything else shows its sentence.
export function disablesEncoderTest(code: string | undefined): boolean {
  return code === "encoder_test_unavailable" || code === "update_worker";
}
