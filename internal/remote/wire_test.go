// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// APILevel feeds the wire's version gate (L-REM-2): the server refuses a worker whose line names any level but its
// own, so the line this package's client sends must read back as exactly Protocol.
func TestTheClientsLineNamesThisWiresLevel(t *testing.T) {
	for _, version := range []string{"", "1.2"} {
		c := &Client{Version: version}
		if level := APILevel(c.protocol()); level != Protocol {
			t.Fatalf("client line %q reads as api=%d; want %d", c.protocol(), level, Protocol)
		}
	}
	if level := APILevel("1.2"); level != 0 {
		t.Fatalf("a line naming no level reads as api=%d; want 0", level)
	}
	if level := APILevel("1.2; api=two"); level != 0 {
		t.Fatalf("a line naming no number reads as api=%d; want 0", level)
	}
	if level := APILevel("1.2;api=1; other=x"); level != 1 {
		t.Fatalf("a packed line reads as api=%d; want 1", level)
	}
}

// TestAProbeLinesDataCrossesTheWire: the job page's Before and after table is built from a probe line's side and file
// summary, so a probe line carries them over the wire and they survive its JSON. No other kind's data is needed on
// the server, so none is sent.
func TestAProbeLinesDataCrossesTheWire(t *testing.T) {
	var sent []Event
	emit := emitter(func(ev Event) { sent = append(sent, ev) })
	tracks := map[string]any{"durationMs": 7_092_000, "sizeBytes": 1000}
	if err := emit.Emit(events.Event{
		Kind: events.KindProbe, Level: events.LevelInfo, Message: "H.264, AC-3",
		Data: map[string]any{"side": "before", "tracks": tracks},
	}); err != nil {
		t.Fatal(err)
	}
	if err := emit.Emit(events.Event{
		Kind: events.KindNote, Level: events.LevelInfo, Message: "a note",
		Data: map[string]any{"not": "the server's business"},
	}); err != nil {
		t.Fatal(err)
	}

	// The worker sends these as JSON; the server reads them back the same way.
	b, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("the wire's own JSON does not read back: %v\n%s", err, b)
	}
	if len(got) != 2 {
		t.Fatalf("%d lines on the wire; want 2", len(got))
	}
	want := map[string]any{"side": "before", "tracks": map[string]any{"durationMs": float64(7_092_000), "sizeBytes": float64(1000)}}
	if !reflect.DeepEqual(got[0].Data, want) {
		t.Fatalf("the probe's data = %#v; want %#v: the table is built from it", got[0].Data, want)
	}
	if got[1].Data != nil {
		t.Fatalf("a note carried data %#v; only a probe's data belongs on the wire", got[1].Data)
	}
}
