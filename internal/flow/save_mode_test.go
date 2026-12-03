// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"encoding/json"
	"testing"
)

// saveFlow is a flow whose only step the save-mode reader looks at is a file.save with these settings.
func saveFlow(t *testing.T, settings map[string]any) Flow {
	t.Helper()
	b, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return Flow{Steps: []StepRef{{Type: "file.save", Settings: b}}}
}

// A workflow saved before whenBigger existed has no such key, and reads as keep: the original is kept when the result
// is bigger, as it always was. Replace anyway only with where = replace and whenBigger = replace.
func TestSaveAnywayIsOnlyTheExplicitReplaceAnyway(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]any
		want     bool
	}{
		{"an old workflow with no whenBigger", map[string]any{"where": "replace"}, false},
		{"keep", map[string]any{"where": "replace", "whenBigger": "keep"}, false},
		{"replace anyway", map[string]any{"where": "replace", "whenBigger": "replace"}, true},
		{"replace anyway, not replacing", map[string]any{"where": "next_to", "whenBigger": "replace"}, false},
	}
	for _, c := range cases {
		if got := saveAnyway(saveFlow(t, c.settings)); got != c.want {
			t.Errorf("%s: saveAnyway = %v; want %v", c.name, got, c.want)
		}
	}
}
