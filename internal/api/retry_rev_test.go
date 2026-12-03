// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
)

// TestManualRetryPinsThePublishedRevisionNotTheDraft: the workflow is published at rev 2 and a newer draft (rev 3) is
// saved after it. A manual Retry through the handler pins the published rev 2, the one the person saw as current when
// they pressed Retry, and never the draft.
func TestManualRetryPinsThePublishedRevisionNotTheDraft(t *testing.T) {
	f := newJobsFixture(t)
	ctx := t.Context()
	flows := flow.Open(f.e.db)
	failed, err := f.q.Get(ctx, f.failed)
	if err != nil {
		t.Fatal(err)
	}
	wf := failed.WorkflowID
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

	rec := f.e.do(http.MethodPost, "/api/v2/jobs/actions", fmt.Sprintf(`{"action":"retry","ids":[%d]}`, f.failed),
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	got, err := f.q.Get(ctx, f.failed)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkflowRev != published {
		t.Fatalf("manual retry pinned revision %d; want the published %d (the draft is %d)", got.WorkflowRev, published, draft)
	}
}
