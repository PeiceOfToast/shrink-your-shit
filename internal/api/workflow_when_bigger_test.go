// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// saveSettingsOf reads the file.save step's settings from a flow.
func saveSettingsOf(t *testing.T, f flow.Flow) map[string]any {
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

// TestWorkflowExportCarriesWhenBigger: a workflow that replaces even a bigger result exports and imports with that
// setting, so a shared file keeps the choice the person made.
func TestWorkflowExportCarriesWhenBigger(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	want := apiFlow(t, "Holidays", 4)
	for i, ref := range want.Steps {
		if ref.Type != "file.save" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		s["where"] = "replace"
		s["whenBigger"] = "replace"
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		want.Steps[i].Settings = b
	}
	rec := e.do(http.MethodPost, "/api/v2/workflows",
		mustJSON(t, map[string]any{"name": want.Name, "flow": want}), write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("create answered %s", rec.Body)
	}
	if rec = e.do(http.MethodPost, "/api/v2/workflows/"+created.ID+"/publish", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workflows/"+created.ID+"/export", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	var file exportFile
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || file.Flow == nil {
		t.Fatalf("export body: %v; %s", err, rec.Body)
	}
	if got := saveSettingsOf(t, *file.Flow)["whenBigger"]; got != "replace" {
		t.Errorf("exported whenBigger = %v; want replace", got)
	}

	rec = e.do(http.MethodPost, "/api/v2/workflows/import", rec.Body.String(), write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var imported importAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil || imported.ID == "" {
		t.Fatalf("import answered %s", rec.Body)
	}
	var served struct {
		Flow flow.Flow `json:"flow"`
	}
	get(t, e, cookie, "/api/v2/workflows/"+imported.ID, &served)
	if got := saveSettingsOf(t, served.Flow)["whenBigger"]; got != "replace" {
		t.Errorf("imported whenBigger = %v; want replace", got)
	}
}
