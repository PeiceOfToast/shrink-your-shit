// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"testing"
)

// A worker removed after its token was checked and before its claim is made gets the same answer as a later claim:
// 401 worker_removed, not a server error.
func TestAClaimThatLosesItsWorkerToARemovalIsRefusedAsRemoved(t *testing.T) {
	e, cookie, a, _, _, _, _ := stagedSetup(t)
	e.srv.beforeClaim = func() {
		rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false)
		if rec.Code != http.StatusNoContent {
			t.Errorf("remove in the claim's gap = %d %s; want 204", rec.Code, rec.Body)
		}
	}
	rec := claimAs(t, e, a.Token)
	if rec.Code != http.StatusUnauthorized || !jsonHas(rec, `"worker_removed"`) {
		t.Fatalf("claim after its worker was removed mid-claim = %d %s; want 401 worker_removed", rec.Code, rec.Body)
	}
}
