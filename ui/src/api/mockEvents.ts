// The mock's live frames. A mock action that changes state also sends its frame, as the server does after a write
// commits, so the pages that show the change refetch it. The mock keeps one copy of its state per tab, so the frames
// reach this tab's pages only.
import type { EventsOptions, Frame } from "./events.ts";

type Sink = (f: Frame) => void;
const sinks = new Set<Sink>();
let seq = 0;

export function emitMockFrame(kind: string, data: unknown = {}): void {
  const f: Frame = { seq: ++seq, kind, data };
  sinks.forEach((s) => s(f));
}

// The live wire's opener in mock mode: the same frames reach the same code as the real stream.
export function openMockEvents(o: EventsOptions): () => void {
  const sink: Sink = (f) => o.onFrame(f);
  sinks.add(sink);
  return () => {
    sinks.delete(sink);
  };
}
