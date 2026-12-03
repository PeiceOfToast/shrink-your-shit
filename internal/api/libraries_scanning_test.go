// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
)

// TestLibraryRowShowsAScanInFlight: while a library's scan runs, its row says scanning with the
// scan's percent; after the scan the row is watching again and carries no percent.
func TestLibraryRowShowsAScanInFlight(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	wfID, _, err := e.flows.CreateFromStarter(context.Background(), "shrink-videos", "Test")
	if err != nil {
		t.Fatal(err)
	}
	mustAddLibraryWithWorkflow(t, e, 1, wfID, t.TempDir())

	e.scans.setStatus(1, library.ScanStatus{Running: true, Done: 3, Total: 4})
	var row pageLibrary
	row = pageLibrary{}
	get(t, e, cookie, "/api/v2/libraries/1", &row)
	if row.Status != "scanning" || row.ScanPct == nil || *row.ScanPct != 75 {
		t.Fatalf("mid-scan row = %+v; want scanning at 75 %%", row)
	}

	e.scans.setStatus(1, library.ScanStatus{Running: true, Done: 0, Total: 0})
	row = pageLibrary{}
	get(t, e, cookie, "/api/v2/libraries/1", &row)
	if row.Status != "scanning" || row.ScanPct != nil {
		t.Fatalf("scan with no total yet = %+v; want scanning with no percent", row)
	}

	e.scans.setStatus(1, library.ScanStatus{})
	row = pageLibrary{}
	get(t, e, cookie, "/api/v2/libraries/1", &row)
	if row.Status != "watching" || row.ScanPct != nil {
		t.Fatalf("after the scan = %+v; want watching with no percent", row)
	}
}

// TestLibraryRowScanYieldsToNeedsWorkflow: a library with no workflow still says needs_workflow
// while it scans, since that is the one thing it must be given first.
func TestLibraryRowScanYieldsToNeedsWorkflow(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	mustAddLibrary(t, e, cookie, "Clips", t.TempDir(), "daily")
	e.scans.setStatus(1, library.ScanStatus{Running: true, Done: 1, Total: 2})

	var row pageLibrary
	row = pageLibrary{}
	get(t, e, cookie, "/api/v2/libraries/1", &row)
	if row.Status != "needs_workflow" {
		t.Fatalf("row = %+v; want needs_workflow", row)
	}
}
