// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// TestRunAgainPinsThePublishedRevisionNotTheDraft: the workflow is published at rev 2 and a newer draft (rev 3) is saved
// after it. Run again through the handler must pin the published rev 2, never the draft.
func TestRunAgainPinsThePublishedRevisionNotTheDraft(t *testing.T) {
	f := newJobsFixture(t)
	ctx := t.Context()
	flows := flow.Open(f.e.db)
	done, err := f.q.Get(ctx, f.done)
	if err != nil {
		t.Fatal(err)
	}
	wf := done.WorkflowID
	cur, err := flows.Revision(ctx, wf, 1)
	if err != nil {
		t.Fatal(err)
	}
	d, err := flows.Draft(ctx, wf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flows.SaveDraft(ctx, wf, cur.Flow, d.Rev); err != nil {
		t.Fatal(err)
	}
	published, err := flows.Publish(ctx, wf, nil, flow.ValidateContext{})
	if err != nil {
		t.Fatal(err)
	}
	d, err = flows.Draft(ctx, wf)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := flows.SaveDraft(ctx, wf, cur.Flow, d.Rev)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := flows.Get(ctx, wf); got.CurrentRev != published || draft <= published {
		t.Fatalf("setup: current %d, draft %d; want a published rev below a newer draft", got.CurrentRev, draft)
	}

	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/jobs/%d/convert-again", f.done), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	got, err := f.q.Get(ctx, f.done)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkflowRev != published {
		t.Fatalf("run again pinned revision %d; want the published %d (the draft is %d)", got.WorkflowRev, published, draft)
	}
}

// TestRunAgainWithNothingPublishedLeavesTheJobUnpinned: a workflow with no published revision answers 200 and leaves
// the job unpinned, the same as before the pin existed. A claim of that job later fails with "no published revision".
func TestRunAgainWithNothingPublishedLeavesTheJobUnpinned(t *testing.T) {
	f := newJobsFixture(t)
	ctx := t.Context()
	flows := flow.Open(f.e.db)
	starter, err := flows.Revision(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	unpublished, _, err := flows.Create(ctx, starter.Flow, "editor")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.e.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET workflow_id = ? WHERE id = ?`, unpublished, f.done)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/jobs/%d/convert-again", f.done), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	got, err := f.q.Get(ctx, f.done)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkflowRev != 0 {
		t.Fatalf("run again pinned revision %d for a workflow with nothing published; want unpinned", got.WorkflowRev)
	}
}
