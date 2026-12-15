// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// oldAppFile is the sentence a file the app cannot read is refused with (the row's words).
const oldAppFile = "This file is from the old app. Make the workflow again here."

// flowShape is a flow as JSON, for comparing a flow the api served with the one that went in.
func flowShape(t *testing.T, f flow.Flow) map[string]any {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// exportFile is WorkflowFile as the api serves it.
type exportFile struct {
	Format        string     `json:"format"`
	FormatVersion int        `json:"formatVersion"`
	AppVersion    string     `json:"appVersion"`
	Flow          *flow.Flow `json:"flow"`
}

// importAnswer is WorkflowImported as the api serves it.
type importAnswer struct {
	ID       string         `json:"id"`
	Problems []flow.Problem `json:"problems"`
}

// saveAndPublish creates a workflow from f and publishes its draft, answering the id.
func saveAndPublish(t *testing.T, e *env, cookie *http.Cookie, f flow.Flow) string {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v2/workflows",
		mustJSON(t, map[string]any{"name": f.Name, "description": f.Description, "flow": f}),
		write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("create answered %s", rec.Body)
	}
	rec = e.do(http.MethodPost, "/api/v2/workflows/"+created.ID+"/publish", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	return created.ID
}

// TestWorkflowExportThenImportMakesANewDraft: the exported file carries the published revision's
// flow under the workflow's name, and importing it saves a new draft with the same flow, never
// changing the original and never publishing anything.
func TestWorkflowExportThenImportMakesANewDraft(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	want := apiFlow(t, "Holidays", 4)
	want.Description = "Films from the trip"

	// A workflow nobody published has nothing a library runs, so there is nothing to export.
	rec := e.do(http.MethodPost, "/api/v2/workflows",
		mustJSON(t, map[string]any{"name": want.Name, "description": want.Description, "flow": want}),
		write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("create answered %s", rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workflows/"+created.ID+"/export", "", withSession(cookie), false)
	if code, message, _ := errorBody(t, rec); rec.Code != http.StatusConflict || code != "not_published" || message == "" {
		t.Fatalf("export of a draft = %d %q %q, want 409 not_published", rec.Code, code, message)
	}
	rec = e.do(http.MethodPost, "/api/v2/workflows/"+created.ID+"/publish", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}

	rec = e.do(http.MethodGet, "/api/v2/workflows/"+created.ID+"/export", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	disposition := rec.Header().Get("Content-Disposition")
	if !strings.Contains(disposition, "attachment") ||
		!strings.Contains(disposition, `filename="workflow-`+created.ID+`.json"`) {
		t.Errorf("Content-Disposition = %q", disposition)
	}
	var file exportFile
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil {
		t.Fatalf("export body: %v; %s", err, rec.Body)
	}
	if file.Format != "syp-workflow" || file.FormatVersion != 1 || file.AppVersion != "test-version" || file.Flow == nil {
		t.Fatalf("export header = %+v", file)
	}
	if got := flowShape(t, *file.Flow); !reflect.DeepEqual(got, flowShape(t, want)) {
		t.Errorf("exported flow = %v, want %v", got, flowShape(t, want))
	}

	// The file imports as a new draft with the same flow, and nothing is published or overwritten.
	rec = e.do(http.MethodPost, "/api/v2/workflows/import", rec.Body.String(), write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var imported importAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil || imported.ID == "" {
		t.Fatalf("import answered %s", rec.Body)
	}
	if imported.ID == created.ID {
		t.Fatal("the import reused the original's id")
	}
	if len(imported.Problems) != 0 {
		t.Errorf("import problems = %+v, want none", imported.Problems)
	}
	var served struct {
		Flow flow.Flow `json:"flow"`
	}
	get(t, e, cookie, "/api/v2/workflows/"+imported.ID, &served)
	if !reflect.DeepEqual(flowShape(t, served.Flow), flowShape(t, want)) {
		t.Errorf("imported flow = %v, want %v", flowShape(t, served.Flow), flowShape(t, want))
	}
	var revs []map[string]any
	get(t, e, cookie, "/api/v2/workflows/"+imported.ID+"/revisions", &revs)
	if len(revs) != 0 {
		t.Errorf("the import published revisions: %v", revs)
	}
	served.Flow = flow.Flow{}
	get(t, e, cookie, "/api/v2/workflows/"+created.ID, &served)
	if !reflect.DeepEqual(flowShape(t, served.Flow), flowShape(t, want)) {
		t.Errorf("the original's flow changed to %v", flowShape(t, served.Flow))
	}
}

// TestWorkflowExportCarriesThePublishedRevision: a draft saved after the publish is not what a
// library runs until it is published, so the export still carries the published flow.
func TestWorkflowExportCarriesThePublishedRevision(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	published := apiFlow(t, "Holidays", 4)
	id := saveAndPublish(t, e, cookie, published)

	// Edit the draft and leave it unpublished: a library still runs the flow that was published.
	draft := apiFlow(t, "Holidays", 6)
	var opened struct {
		Rev int `json:"rev"`
	}
	get(t, e, cookie, "/api/v2/workflows/"+id, &opened)
	rec := e.do(http.MethodPut, "/api/v2/workflows/"+id+"/draft",
		mustJSON(t, map[string]any{"flow": draft, "baseRev": opened.Rev}), write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("save the draft: %d %s", rec.Code, rec.Body)
	}
	var served struct {
		Flow flow.Flow `json:"flow"`
	}
	get(t, e, cookie, "/api/v2/workflows/"+id, &served)
	if !reflect.DeepEqual(flowShape(t, served.Flow), flowShape(t, draft)) {
		t.Fatalf("the draft edit did not take: %v", flowShape(t, served.Flow))
	}

	rec = e.do(http.MethodGet, "/api/v2/workflows/"+id+"/export", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	var file exportFile
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || file.Flow == nil {
		t.Fatalf("export body: %v; %s", err, rec.Body)
	}
	if got, want := flowShape(t, *file.Flow), flowShape(t, published); !reflect.DeepEqual(got, want) {
		t.Errorf("exported %v; want the published flow %v, not the unpublished draft", got, want)
	}
}

// TestWorkflowImportRefusesFilesThatAreNotItsOwn: anything that is not this app's file — the old
// app's export, a file that is not JSON, one with no flow — is refused with the row's sentence, a
// version this build does not read is refused plainly, and neither adds a workflow.
func TestWorkflowImportRefusesFilesThatAreNotItsOwn(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	good := apiFlow(t, "Holidays", 4)
	before := listWorkflowRows(t, e, cookie)

	cases := []struct {
		name    string
		body    string
		code    string
		message string
	}{
		{"the old app's file", `{"format":"fileflows","formatVersion":1,"nodes":[],"edges":[]}`,
			"not_a_workflow", oldAppFile},
		{"not JSON", "this is not a workflow file", "not_a_workflow", oldAppFile},
		{"no flow", `{"format":"syp-workflow","formatVersion":1}`,
			"not_a_workflow", oldAppFile},
		{"a newer format", mustJSON(t, map[string]any{
			"format": "syp-workflow", "formatVersion": 2, "appVersion": "9.9.9", "flow": good,
		}), "not_a_workflow", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := e.do(http.MethodPost, "/api/v2/workflows/import", c.body, write(withSession(cookie)), false)
			code, message, _ := errorBody(t, rec)
			if rec.Code != http.StatusBadRequest || code != c.code {
				t.Fatalf("import = %d %q %q, want 400 %s", rec.Code, code, message, c.code)
			}
			if c.message != "" && message != c.message {
				t.Errorf("message = %q, want %q", message, c.message)
			}
			if c.name == "a newer format" && (message == oldAppFile || !strings.Contains(message, "format version 2")) {
				t.Errorf("a newer format says %q; want a plain version refusal", message)
			}
		})
	}

	// A file of this format whose flow is not the three steps is the editor's own invalid_flow.
	twoSteps := good
	twoSteps.Steps = good.Steps[:2]
	rec := e.do(http.MethodPost, "/api/v2/workflows/import", mustJSON(t, map[string]any{
		"format": "syp-workflow", "formatVersion": 1, "appVersion": "0.9.4", "flow": twoSteps,
	}), write(withSession(cookie)), false)
	if code, message, _ := errorBody(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_flow" || message == "" {
		t.Fatalf("import of a two-step flow = %d %q %q, want 400 invalid_flow", rec.Code, code, message)
	}

	if after := listWorkflowRows(t, e, cookie); len(after) != len(before) {
		t.Errorf("the refusals added workflows: %d rows, want %d", len(after), len(before))
	}
}

// TestWorkflowImportRefusesARealOldAppExport: a real old-app flow export (testdata/fileflows-flow.json) is refused
// with the old app's sentence, and nothing is saved.
func TestWorkflowImportRefusesARealOldAppExport(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	before := listWorkflowRows(t, e, cookie)
	body, err := os.ReadFile(filepath.Join("testdata", "fileflows-flow.json"))
	if err != nil {
		t.Fatal(err)
	}

	rec := e.do(http.MethodPost, "/api/v2/workflows/import", string(body), write(withSession(cookie)), false)
	code, message, _ := errorBody(t, rec)
	if rec.Code != http.StatusBadRequest || code != "not_a_workflow" || message != oldAppFile {
		t.Fatalf("import of the old app's export = %d %q %q, want 400 not_a_workflow %q", rec.Code, code, message, oldAppFile)
	}
	if after := listWorkflowRows(t, e, cookie); len(after) != len(before) {
		t.Errorf("the old app's export was saved: %d rows, want %d", len(after), len(before))
	}
}

// TestWorkflowImportRefusesAFlowWithTheWrongFormat: a file shaped as this app writes it, with a valid flow, but with no
// format or another app's format, is refused by the format check alone (the flow is there, so only the format refuses it).
func TestWorkflowImportRefusesAFlowWithTheWrongFormat(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	good := apiFlow(t, "Holidays", 4)
	before := listWorkflowRows(t, e, cookie)

	for _, c := range []struct {
		name, format string
	}{
		{"no format", ""},
		{"another app's format", "fileflows"},
	} {
		t.Run(c.name, func(t *testing.T) {
			file := map[string]any{"formatVersion": 1, "appVersion": "0.9.4", "flow": good}
			if c.format != "" {
				file["format"] = c.format
			}
			rec := e.do(http.MethodPost, "/api/v2/workflows/import", mustJSON(t, file), write(withSession(cookie)), false)
			code, message, _ := errorBody(t, rec)
			if rec.Code != http.StatusBadRequest || code != "not_a_workflow" || message != oldAppFile {
				t.Fatalf("import = %d %q %q, want 400 not_a_workflow %q", rec.Code, code, message, oldAppFile)
			}
		})
	}
	if after := listWorkflowRows(t, e, cookie); len(after) != len(before) {
		t.Errorf("the refused files were saved: %d rows, want %d", len(after), len(before))
	}
}

// TestWorkflowImportAnswersTheCheck: a file whose flow has a problem is still saved as a draft,
// and the answer carries the check's problems so the page shows them before publishing.
func TestWorkflowImportAnswersTheCheck(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	bad := apiFlow(t, "Ten-bit H.264", 4)
	settings, err := json.Marshal(map[string]any{
		"format": "h264", "quality": 4, "useGpu": false, "ifGpuFails": "cpu", "bitDepth": 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	bad.Steps[0].Settings = settings

	rec := e.do(http.MethodPost, "/api/v2/workflows/import", mustJSON(t, map[string]any{
		"format": "syp-workflow", "formatVersion": 1, "appVersion": "0.9.4", "flow": bad,
	}), write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var imported importAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil {
		t.Fatalf("import answered %s", rec.Body)
	}
	found := false
	for _, p := range imported.Problems {
		if strings.Contains(p.Message, "10-bit H.264") {
			found = true
		}
	}
	if !found {
		t.Errorf("import problems = %+v, want the 10-bit H.264 problem", imported.Problems)
	}
	row := rowNamed(t, listWorkflowRows(t, e, cookie), imported.ID)
	if row.ProblemCount != len(imported.Problems) || row.State != "problems" {
		t.Errorf("imported row = %+v, want %d problems and state \"problems\"", row, len(imported.Problems))
	}
	if row.MadeWith != "editor" {
		t.Errorf("madeWith = %q, want editor", row.MadeWith)
	}
}

// TestWorkflowImportCapsTheFile: the import reads at most the api's body cap, so a huge file is
// refused before it is read whole.
func TestWorkflowImportCapsTheFile(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	rec := e.do(http.MethodPost, "/api/v2/workflows/import",
		strings.Repeat("a", maxBody+1), write(withSession(cookie)), false)
	if code, message, _ := errorBody(t, rec); rec.Code != http.StatusBadRequest || code != "too_large" || message == "" {
		t.Fatalf("import of an oversized file = %d %q %q, want 400 too_large", rec.Code, code, message)
	}
}
