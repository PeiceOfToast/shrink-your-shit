// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// sink records the events the log writes.
type sink struct{ got []events.Event }

func (s *sink) Emit(e events.Event) error {
	s.got = append(s.got, e)
	return nil
}

// A file the workflow cannot plan is written to the Log with the planner's own sentence, as a warning on its library,
// and the same refusal is not written again on the next scan.
func TestAFileTheWorkflowCannotPlanIsLoggedOncePerRefusal(t *testing.T) {
	refused := &flow.PlanError{Code: "save.would_land_on_source",
		Message: "The new file would take the original's name; add a suffix."}
	var u unplannedLog
	var bus sink
	u.observe(&bus, 7, "Movies/clip.mkv", refused)
	u.observe(&bus, 7, "Movies/clip.mkv", refused)
	u.observe(&bus, 7, "Movies/clip.mkv", refused)
	if len(bus.got) != 1 {
		t.Fatalf("events = %d; want 1 for three scans of one refusal", len(bus.got))
	}
	e := bus.got[0]
	if e.Level != events.LevelWarn || e.Kind != events.KindWarning || e.Source != "library" || e.LibraryID != "7" {
		t.Errorf("event = level %q kind %q source %q library %q; want a library warning on library 7",
			e.Level, e.Kind, e.Source, e.LibraryID)
	}
	want := "Left Movies/clip.mkv alone: the workflow could not plan it: The new file would take the original's name; add a suffix."
	if e.Message != want {
		t.Errorf("message = %q\nwant %q", e.Message, want)
	}
}

// A file that plans again is forgotten, so a later refusal is written again; another file is written on its own.
func TestALaterRefusalIsWrittenAgainAndOtherFilesAreNotHidden(t *testing.T) {
	refused := errors.New("video.no_video: The file has no picture.")
	var u unplannedLog
	var bus sink
	u.observe(&bus, 7, "a.mkv", refused)
	u.observe(&bus, 7, "b.mkv", refused)
	u.observe(&bus, 7, "a.mkv", nil)
	u.observe(&bus, 7, "a.mkv", refused)
	if len(bus.got) != 3 {
		t.Fatalf("events = %d; want 3 (a, b, then a again after it planned)", len(bus.got))
	}
	if !strings.Contains(bus.got[1].Message, "b.mkv") || !strings.Contains(bus.got[2].Message, "a.mkv") {
		t.Errorf("messages = %q, %q; want b.mkv then a.mkv", bus.got[1].Message, bus.got[2].Message)
	}
}
