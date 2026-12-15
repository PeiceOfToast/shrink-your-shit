// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// A two-pass encode's progress names its pass for the page ("Pass 1 of 2"); a one-pass encode's leaves both out.
func TestProgressNamesTheTwoPasses(t *testing.T) {
	two, err := json.Marshal(progressOf(events.Progress{Pct: 25, Pass: 1, Passes: 2}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(two), `"pass":1,"passes":2`) {
		t.Errorf("two passes = %s, want pass 1 of 2", two)
	}
	one, err := json.Marshal(progressOf(events.Progress{Pct: 25}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(one), "pass") {
		t.Errorf("one pass = %s, want no pass fields", one)
	}
}
