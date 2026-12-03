// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// The workflow file (page 04, "Export / Import"): one workflow written out as a file and read back
// in as a new workflow. The file is the app's own format; the old app's exports are not converted.

// The file's header (research: workflow-architecture.md §3.2). The format's name is what tells the
// app's own file from everything else.
const (
	workflowFileFormat  = "syp-workflow"
	workflowFileVersion = 1
)

// workflowFileJSON is the exported file: its header and the published revision's flow. The flow
// carries the workflow's name and description, so the file keeps one copy of each and import has
// nothing to reconcile. It is WorkflowFile in ui/src/api/flowTypes.ts.
type workflowFileJSON struct {
	Format        string     `json:"format"`
	FormatVersion int        `json:"formatVersion"`
	AppVersion    string     `json:"appVersion"`
	Flow          *flow.Flow `json:"flow"`
}

// exportWorkflow answers GET /api/v2/workflows/{id}/export: the published revision's flow as a
// file a browser saves. A draft nobody published is not what a library runs, so there is nothing
// to export until it is. The flow's name and description are the workflow's own, so a workflow
// renamed since its last publish exports under the name the person sees.
func (s *Server) exportWorkflow(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	id, ok := pathID(r, "id")
	if !ok {
		writeWorkflowNotFound(w)
		return
	}
	wf, err := rs.Workflows.Get(r.Context(), id)
	if errors.Is(err, flow.ErrNotFound) {
		writeWorkflowNotFound(w)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if wf.CurrentRev == 0 {
		writeError(w, http.StatusConflict, "not_published", "Publish this workflow before exporting it.", "", 0)
		return
	}
	rev, err := rs.Workflows.Revision(r.Context(), id, wf.CurrentRev)
	if err != nil {
		internalError(w)
		return
	}
	f := rev.Flow
	f.Name, f.Description = wf.Name, wf.Description
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="workflow-%d.json"`, id))
	writeJSON(w, http.StatusOK, workflowFileJSON{
		Format:        workflowFileFormat,
		FormatVersion: workflowFileVersion,
		AppVersion:    s.version,
		Flow:          &f,
	})
}

// workflowImportedJSON is the import's answer: the new workflow's id and the editor's check of the
// flow it holds. It is WorkflowImported in ui/src/api/flowTypes.ts.
type workflowImportedJSON struct {
	ID       string         `json:"id"`
	Problems []flow.Problem `json:"problems"`
}

// importWorkflow answers POST /api/v2/workflows/import: the file becomes a NEW workflow's draft,
// never an existing workflow's. The page sends the file's own bytes. The flow is checked exactly
// as the editor checks it, and the answer carries the problems so the page can show them before
// the person publishes.
func (s *Server) importWorkflow(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusBadRequest, "too_large", "That file is too large to import.", "", 0)
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "The request could not be read.", "", 0)
		return
	}
	var file workflowFileJSON
	if err := json.Unmarshal(raw, &file); err != nil || file.Format != workflowFileFormat || file.Flow == nil {
		// A file that does not name this app's format, or does not hold a flow, is the old app's
		// export or not a workflow file: nothing here converts it, so the person makes it again.
		writeError(w, http.StatusBadRequest, "not_a_workflow",
			"This file is from the old app. Make the workflow again here.", "", 0)
		return
	}
	if file.FormatVersion != workflowFileVersion {
		// Not the old app: a file in this format this build does not read. Said plainly, because a
		// newer syp can open it and making the workflow again is not the fix.
		writeError(w, http.StatusBadRequest, "not_a_workflow",
			fmt.Sprintf("This file is in format version %d. This version of syp opens format version %d.",
				file.FormatVersion, workflowFileVersion), "", 0)
		return
	}
	f := *file.Flow
	if err := flow.CheckShape(f); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_flow", err.Error(), "", 0)
		return
	}
	if strings.TrimSpace(f.Name) == "" {
		f.Name = "Imported workflow"
	}
	// Only the new row's draft is written: nothing is published, and no existing workflow is touched.
	id, _, err := rs.Workflows.Create(r.Context(), f, "editor")
	if err != nil {
		internalError(w)
		return
	}
	rep := flow.Validate(f, flow.ValidateContext{Env: s.checkEnv()})
	s.workflowChanged(rs, id)
	writeJSON(w, http.StatusCreated, workflowImportedJSON{
		ID:       strconv.FormatInt(id, 10),
		Problems: rep.Problems,
	})
}
