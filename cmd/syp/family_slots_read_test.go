// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// A card family the built-in worker cannot count must not get "no limit": with no limit, two jobs picked onto the one
// Quick Sync place both run hevc_qsv at once (field-test check b). The worker's own family setting is the limit; when it
// cannot be read, the family gets one place.

// The setting cannot be read (the database is closed): the family still gets one place, not no limit.
func TestAFamilyWhoseSlotsCannotBeReadGetsOnePlace(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	wk := openWorkerStoreOn(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := familySlots(wk, nil)(encode.FamilyQSV); got != 1 {
		t.Errorf("QSV slots after the setting failed to read = %d, want 1 (one place, not no limit)", got)
	}
}

// The family is not in the worker's resolved list (no card has reported it yet): it gets one place, not no limit.
func TestAFamilyNotInTheListGetsOnePlace(t *testing.T) {
	wk := openWorkerStore(t)
	if got := familySlots(wk, nil)(encode.FamilyQSV); got != 1 {
		t.Errorf("QSV slots with QSV not in the list = %d, want 1 (one place, not no limit)", got)
	}
}
