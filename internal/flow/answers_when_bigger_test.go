// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"encoding/json"
	"testing"
)

// The guided answer whenBigger round-trips with the save step: replace anyway writes the setting, keep and an
// absent setting write nothing, and a flow read back gives the answer it was built from.
func TestGuidedWhenBiggerRoundTrips(t *testing.T) {
	cases := []struct {
		name       string
		original   string
		whenBigger string
		wantKey    bool
	}{
		{"replace anyway", "replace", "replace", true},
		{"replace and keep", "replace", "keep", false},
		{"next to the original", "next_to_original", "keep", false},
	}
	for _, c := range cases {
		a := MergeAnswers(Answers{"original": c.original, "whenBigger": c.whenBigger}, DefaultAnswers())
		f, problems := FromAnswers(a, DefaultAnswers())
		if len(problems) > 0 {
			t.Fatalf("%s: problems %+v", c.name, problems)
		}
		_, has := saveSettingsForTest(t, f)["whenBigger"]
		if has != c.wantKey {
			t.Errorf("%s: whenBigger written = %v; want %v", c.name, has, c.wantKey)
		}
		back, ok := ToAnswers(f)
		if !ok {
			t.Fatalf("%s: the flow is not a guided one", c.name)
		}
		if got := back["whenBigger"]; c.original == "replace" && got != c.whenBigger {
			t.Errorf("%s: read back whenBigger = %v; want %v", c.name, got, c.whenBigger)
		}
	}
}

// saveSettingsForTest decodes the file.save step's settings of a flow built by FromAnswers.
func saveSettingsForTest(t *testing.T, f Flow) map[string]any {
	t.Helper()
	for _, ref := range f.Steps {
		if ref.Type != "file.save" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Fatal("no file.save step")
	return nil
}
