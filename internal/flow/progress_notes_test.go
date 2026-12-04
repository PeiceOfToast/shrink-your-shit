package flow

import (
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// progressNotes is every stored kind=note event a recorder saw, in order.
func progressNotes(evs []events.Event) []events.Event {
	var notes []events.Event
	for _, ev := range evs {
		if ev.Kind == events.KindNote {
			notes = append(notes, ev)
		}
	}
	return notes
}

// A long encode whose percent is stuck (here, five minutes at 96%) stores one progress note, not
// one per tick. The live progress frames are not notes and must keep coming.
func TestStuckPercentStoresOneProgressNote(t *testing.T) {
	rec := &progressRecorder{}
	start := time.Unix(5000, 0)
	now := start
	e := &engine{in: RunInput{JobID: 3}, env: Env{Bus: rec, Now: func() time.Time { return now }}}
	cb, finish := e.progress(100 * time.Second)
	// Five minutes of ticks every 10 s at the same position: the old code stored thirty notes.
	for i := 0; i < 30; i++ {
		now = start.Add(time.Duration(i) * 10 * time.Second)
		cb(media.Progress{OutTime: 96 * time.Second, FPS: 24, Speed: 1})
	}
	finish()
	notes := progressNotes(rec.all())
	if len(notes) != 1 {
		t.Fatalf("notes = %d; want 1 for a stuck percent", len(notes))
	}
	if !strings.HasPrefix(notes[0].Message, "Encoded 96%") {
		t.Errorf("note = %q; want the stuck percent", notes[0].Message)
	}
	var live int
	for _, ev := range rec.all() {
		if ev.Kind == events.KindProgress {
			live++
		}
	}
	if live == 0 {
		t.Error("the live progress frame stopped with the note change")
	}
}

// A percent that moves inside the note interval waits for it; the note that lands carries the newer percent.
func TestProgressNoteWaitsForTheIntervalThenStoresTheNewPercent(t *testing.T) {
	rec := &progressRecorder{}
	start := time.Unix(6000, 0)
	now := start
	e := &engine{in: RunInput{JobID: 4}, env: Env{Bus: rec, Now: func() time.Time { return now }}}
	cb, _ := e.progress(100 * time.Second)
	for i, out := range []time.Duration{10, 11, 12, 13} {
		now = start.Add(time.Duration(i*10) * time.Second)
		cb(media.Progress{OutTime: out * time.Second, Speed: 1})
	}
	notes := progressNotes(rec.all())
	if len(notes) != 2 {
		t.Fatalf("notes = %d; want 2 (first tick, then the first change after the interval)", len(notes))
	}
	if !strings.HasPrefix(notes[1].Message, "Encoded 13%") {
		t.Errorf("second note = %q; want the percent at the interval", notes[1].Message)
	}
}

// The run's last percent is stored even when it arrives inside the interval, so the stored history
// ends at the real end of the encode.
func TestFinalProgressNoteIsStored(t *testing.T) {
	rec := &progressRecorder{}
	start := time.Unix(7000, 0)
	now := start
	e := &engine{in: RunInput{JobID: 5}, env: Env{Bus: rec, Now: func() time.Time { return now }}}
	cb, finish := e.progress(100 * time.Second)
	cb(media.Progress{OutTime: 10 * time.Second, Speed: 1})
	now = start.Add(10 * time.Second)
	cb(media.Progress{OutTime: 50 * time.Second, Speed: 1})
	finish()
	notes := progressNotes(rec.all())
	if len(notes) != 2 {
		t.Fatalf("notes = %d; want 2 (the first tick and the final line)", len(notes))
	}
	if !strings.HasPrefix(notes[1].Message, "Encoded 50%") {
		t.Errorf("final note = %q; want the last percent", notes[1].Message)
	}
}
