package events

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// nextChanged reads the next event from ch, waiting up to 5 s, and fails the test on a timeout.
func nextChanged(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("the subscription closed")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no changed frame within 5 s")
		return Event{}
	}
}

// noChanged fails the test if any frame arrives within d.
func noChanged(t *testing.T, ch <-chan Event, d time.Duration) {
	t.Helper()
	select {
	case e, ok := <-ch:
		if ok {
			t.Fatalf("unexpected frame %q (id %v) within %v", e.Kind, e.Data["id"], d)
		}
		t.Fatal("the subscription closed")
	case <-time.After(d):
	}
}

// TestChangedIsLeadingAndCoalesced: the first frame of a burst goes at once, and the burst's later calls leave only one
// more frame when the window ends — so the newest change always reaches a page.
func TestChangedIsLeadingAndCoalesced(t *testing.T) {
	b, err := New(Options{Clock: clockFn()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeBus(t, b)
	b.changeEvery = 40 * time.Millisecond

	ch, unsub := b.Subscribe(Filter{})
	defer unsub()

	b.Changed(KindWorkerChanged, "w1")
	first := nextChanged(t, ch)
	if first.Kind != KindWorkerChanged || first.Data["id"] != "w1" {
		t.Fatalf("first frame = %q id %v, want worker.changed id w1", first.Kind, first.Data["id"])
	}

	// Four more inside the window leave exactly one trailing frame, not four.
	for i := 0; i < 4; i++ {
		b.Changed(KindWorkerChanged, "w1")
	}
	noChanged(t, ch, 10*time.Millisecond)
	trailing := nextChanged(t, ch)
	if trailing.Kind != KindWorkerChanged || trailing.Data["id"] != "w1" {
		t.Fatalf("trailing frame = %q id %v, want worker.changed id w1", trailing.Kind, trailing.Data["id"])
	}
	noChanged(t, ch, 80*time.Millisecond) // nothing else: one burst, one leading and one trailing frame
}

// TestChangedDataIsTheIdOrNull: a frame names one thing, or the whole page with null.
func TestChangedDataIsTheIdOrNull(t *testing.T) {
	b, err := New(Options{Clock: clockFn()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeBus(t, b)

	ch, unsub := b.Subscribe(Filter{})
	defer unsub()

	b.Changed(KindHealthChanged, "check-1")
	if e := nextChanged(t, ch); e.Data["id"] != "check-1" {
		t.Fatalf("id = %v, want check-1", e.Data["id"])
	}
	b.Changed(KindSummary, "")
	e := nextChanged(t, ch)
	if e.Kind != KindSummary {
		t.Fatalf("kind = %q, want summary", e.Kind)
	}
	if v, ok := e.Data["id"]; !ok || v != nil {
		t.Fatalf("id = %v (present %v), want null", v, ok)
	}
}

// TestChangedIsNeverStored: the table and the system log both refuse a changed frame, so a reconnect refetches the
// page instead of replaying one, and the System log keeps only the lines a person reads.
func TestChangedIsNeverStored(t *testing.T) {
	db := openTestDB(t)
	dir := t.TempDir()
	b, err := New(Options{Clock: clockFn(), DB: db, DataDir: dir, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.Emit(note("someone wrote")); err != nil {
		t.Fatal(err)
	}
	b.Changed(KindWorkerChanged, "w1")
	b.Changed(KindLogCounts, "")
	// A wait the trailing timer of a burst would fire in, if one were left open.
	time.Sleep(50 * time.Millisecond)
	closeBus(t, b)

	evs, _, err := b.Query(context.Background(), Filter{}, Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Message != "someone wrote" {
		t.Fatalf("stored events = %d, want just the note", len(evs))
	}
	log, err := os.ReadFile(filepath.Join(dir, "logs", "system.log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "\n"); n != 1 {
		t.Fatalf("system.log has %d lines, want just the note:\n%s", n, log)
	}
}

// TestChangedIgnoresAStoredKind: Changed only makes the live frames; a kind that is stored is not one.
func TestChangedIgnoresAStoredKind(t *testing.T) {
	b, err := New(Options{Clock: clockFn()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeBus(t, b)

	ch, unsub := b.Subscribe(Filter{})
	defer unsub()

	b.Changed(KindNote, "anything")
	noChanged(t, ch, 20*time.Millisecond)
}

// TestLogCountsFollowsACommittedAppLine: the frame for the page's counts comes after the warning is in the table, so a
// page that refetches on it sees the line. A job's warning and an info line do not move the counts.
func TestLogCountsFollowsACommittedAppLine(t *testing.T) {
	db := openTestDB(t)
	b, err := New(Options{Clock: clockFn(), DB: db})
	if err != nil {
		t.Fatal(err)
	}
	defer closeBus(t, b)
	b.countEvery = 20 * time.Millisecond

	ch, unsub := b.Subscribe(Filter{Kind: KindLogCounts})
	defer unsub()

	if err := b.Emit(Event{Kind: KindNote, Level: LevelInfo, Source: "Scanner", Message: "just a line"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Emit(jobNote(9, "a job's warning")); err != nil {
		t.Fatal(err)
	}
	jobWarn := jobNote(9, "a job's warning")
	jobWarn.Level = LevelWarn
	if err := b.Emit(jobWarn); err != nil {
		t.Fatal(err)
	}
	noChanged(t, ch, 100*time.Millisecond)

	warn := Event{Kind: KindNote, Level: LevelWarn, Source: "Scanner", Message: "a warning"}
	if err := b.Emit(warn); err != nil {
		t.Fatal(err)
	}
	e := nextChanged(t, ch)
	if e.Kind != KindLogCounts {
		t.Fatalf("frame = %q, want log.counts", e.Kind)
	}
	// The commit that carries the warning happened before the frame, so the page's refetch counts it.
	evs, _, err := b.Query(context.Background(), Filter{AppOnly: true, MinLevel: LevelWarn}, Page{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Message != "a warning" {
		t.Fatalf("stored warnings = %d, want the app-wide one", len(evs))
	}
}
