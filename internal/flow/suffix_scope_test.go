// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"encoding/json"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// saveNameSuffix reads the nameSuffix the save step of a guided flow carries.
func saveNameSuffix(t *testing.T, f flow.Flow) string {
	t.Helper()
	for _, ref := range f.Steps {
		if ref.ID != "save" {
			continue
		}
		var s struct {
			NameSuffix string `json:"nameSuffix"`
		}
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		return s.NameSuffix
	}
	t.Fatal("no save step")
	return ""
}

// The default suffix is for a file saved next to its original only: a replace, a folder and a beside-library save keep
// their own names, and the guided answers they make carry no suffix.
func TestOnlyNextToOriginalTakesTheDefaultSuffix(t *testing.T) {
	cases := []struct {
		original string
		folder   string
		want     string
	}{
		{"next_to_original", "", "shrunk"},
		{"replace", "", ""},
		{"one_folder", "/srv/out", ""},
		{"beside_library", "/srv/lib (smaller)", ""},
	}
	for _, c := range cases {
		t.Run(c.original, func(t *testing.T) {
			answers := answersWith(map[string]any{"original": c.original, "folder": c.folder})
			f, problems := flow.FromAnswers(answers, flow.DefaultAnswers())
			if len(problems) > 0 {
				t.Fatalf("FromAnswers = %+v", problems)
			}
			if got := saveNameSuffix(t, f); got != c.want {
				t.Errorf("save nameSuffix = %q; want %q", got, c.want)
			}
		})
	}
}

// The stored answers keep the suffix only for next-to-original, the same as the flow does: a replace, a folder or a
// beside-library answers object carries no nameSuffix, so a later save cannot write one back in.
func TestNormalizeKeepsTheSuffixOnlyForNextToOriginal(t *testing.T) {
	cases := []struct {
		original string
		want     string
	}{
		{"next_to_original", "shrunk"},
		{"replace", ""},
		{"one_folder", ""},
		{"beside_library", ""},
	}
	for _, c := range cases {
		t.Run(c.original, func(t *testing.T) {
			got := flow.NormalizeAnswers(flow.Answers{"original": c.original}, flow.DefaultAnswers())
			suffix, _ := got["nameSuffix"].(string)
			if suffix != c.want {
				t.Errorf("nameSuffix = %q; want %q", suffix, c.want)
			}
			if _, present := got["nameSuffix"]; present && c.want == "" {
				t.Errorf("nameSuffix key is present for %s; want it absent", c.original)
			}
		})
	}
}
