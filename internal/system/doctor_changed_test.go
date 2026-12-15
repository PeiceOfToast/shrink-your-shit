// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package system

import (
	"context"
	"testing"
)

// TestDoctorReportsChangedStatuses: a pass that moved a check's status calls Changed once, so the page showing the
// health section refetches; a pass where nothing moved does not, whatever it said.
func TestDoctorReportsChangedStatuses(t *testing.T) {
	src, _ := healthy(t)
	free := uint64(400 << 30)
	src.DiskFree = func(string) (uint64, error) { return free, nil }
	changes := 0
	src.Changed = func() { changes++ }
	d := NewDoctor(src)
	ctx := context.Background()

	// The first pass has no earlier status to cross from, so it reports nothing.
	d.Run(ctx)
	if changes != 0 {
		t.Fatalf("the first pass reported %d changes, want none", changes)
	}
	d.Run(ctx)
	if changes != 0 {
		t.Fatalf("an unchanged pass reported %d changes, want none", changes)
	}

	// The disk filling up moves disk's status, even though the library's warning does not follow (it only warns
	// when the library's own disk is low; here both checks read the same number).
	free = 3 << 30
	d.Run(ctx)
	if changes != 1 {
		t.Fatalf("the pass that moved a status reported %d changes, want one", changes)
	}
	d.Run(ctx)
	if changes != 1 {
		t.Fatalf("the pass after the change reported %d changes in total, want it to stay one", changes)
	}
}
