package events

import (
	"io"
	"testing"
)

// A job's latest progress is kept while it runs, read by the Jobs list and overview, and cleared when the job ends.
func TestLiveProgressIsKeptWhileTheJobRunsAndClearedAtItsEnd(t *testing.T) {
	b, err := New(Options{Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(t.Context())

	if err := b.Emit(Event{JobID: 7, Kind: KindProgress, Level: LevelInfo, Source: "flow",
		Progress: &Progress{Pct: 42, Speed: 1.5, ETAms: 90000, FPS: 24, Encoder: "hevc_qsv"}}); err != nil {
		t.Fatal(err)
	}
	p, ok := b.LiveProgress(7)
	if !ok || p.Pct != 42 || p.Speed != 1.5 || p.ETAms != 90000 || p.FPS != 24 || p.Encoder != "hevc_qsv" {
		t.Fatalf("live progress = %+v, %v; want the event's values", p, ok)
	}

	if err := b.Emit(Event{JobID: 7, Kind: KindDone, Level: LevelInfo, Source: "flow"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.LiveProgress(7); ok {
		t.Errorf("live progress survived the job's end")
	}
}
