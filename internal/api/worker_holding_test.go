// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// Why a paired machine takes no work (page 10): it rides every hello, so the server always has the latest reason,
// and it clears as soon as the machine sends none. The words are a worker's, so the server keeps only a known
// code and a sentence a page may show.

// sayHolding is a paired worker's hello whose body carries the reason it takes no work.
func sayHolding(t *testing.T, e *env, token, body string) {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", body, workerAuth(token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello %s = %d %s", body, rec.Code, rec.Body)
	}
}

func TestAPairedMachinesReasonForTakingNoWork(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")

	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a machine that has said nothing = %+v; want holdingBack null", row)
	}

	message := "Not taking work: 1.2 GB free on /data/work, below the 2.1 GB it keeps free."
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	row := findWorker(t, e, cookie, a.WorkerID)
	if row == nil || row.HoldingBack == nil || row.HoldingBack.Code != "low_disk" || row.HoldingBack.Message != message {
		t.Fatalf("the row while short of room = %+v; want low_disk with its sentence", row)
	}
	// Its own page carries it too.
	rec := e.do(http.MethodGet, "/api/v2/workers/"+a.WorkerID, "", withSession(cookie), false)
	var detail workerDetailJSON
	decodeInto(t, rec, &detail)
	if detail.HoldingBack == nil || detail.HoldingBack.Message != message {
		t.Fatalf("the machine's page = %+v; want the reason", detail.HoldingBack)
	}

	// Only a known code is kept, and the sentence is cleaned at the trust boundary: control characters go, and it
	// is capped at 200 characters.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "something_else", "message": "not for a page"},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("an unknown code = %+v; want holdingBack null", row)
	}

	// A machine without ffmpeg or ffprobe says so the same way, and that code is kept.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "missing_tool", "message": "Not taking work: ffprobe not found."},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != "missing_tool" || row.HoldingBack.Message != "Not taking work: ffprobe not found." {
		t.Fatalf("a machine without a tool = %+v; want missing_tool", row)
	}
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": "\x1b[31mnot\nfor\ta page: " + strings.Repeat("a", 300)},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Message != "[31mnotfora page: "+strings.Repeat("a", 182) {
		t.Fatalf("a worker's own words on its row = %+v; want controls gone and 200 characters", row)
	}

	// A hello with no reason clears it, and so does going offline: the page shows what is true now.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	sayHolding(t, e, a.Token, "")
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("after a hello with no reason = %+v; want holdingBack null", row)
	}
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	e.clock.Advance(remote.OfflineAfter + time.Second)
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.State != "offline" || row.HoldingBack != nil {
		t.Fatalf("an offline machine = %+v; want offline with holdingBack null", row)
	}
}
