// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"errors"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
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

// A read that worked and then fails keeps the family's last slots: the second answer is the first read's 2, not one
// place and not no limit.
func TestAFailedReadKeepsTheLastSlots(t *testing.T) {
	reads := []func() ([]workers.Family, error){
		func() ([]workers.Family, error) { return []workers.Family{fam("qsv", hw.FamilyOK, 2)}, nil },
		func() ([]workers.Family, error) { return nil, errors.New("database is locked") },
	}
	n := 0
	slots := familySlotsFrom(func() ([]workers.Family, error) {
		read := reads[n]
		n++
		return read()
	})
	if got := slots(encode.FamilyQSV); got != 2 {
		t.Fatalf("first read = %d, want 2", got)
	}
	if got := slots(encode.FamilyQSV); got != 2 {
		t.Errorf("after a failed read = %d, want the last 2 (not 1, not no limit)", got)
	}
}

// A family the person set to 0 with a working read gets 0, and the picker skips it: no job is sent to a family at 0
// (so none waits on it), and the picker answers the processor.
func TestAFamilySetToZeroIsSkippedByThePicker(t *testing.T) {
	fams := []workers.Family{fam("qsv", hw.FamilyOK, 0), fam("cpu", hw.FamilyOK, 1)}
	slots := familySlotsFrom(func() ([]workers.Family, error) { return fams, nil })
	if got := slots(encode.FamilyQSV); got != 0 {
		t.Fatalf("QSV slots with a working read = %d, want 0", got)
	}
	got, err := pickerOf(t, cardAnswer(t, []string{"qsv"}, nil), fams)(flow.Want{Codec: encode.CodecHEVC})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got.Rungs {
		if r.Family == encode.FamilyQSV {
			t.Errorf("the picker sent a job to QSV at 0 slots: %+v", got)
		}
	}
}

// A cold start with no read ever working gives one place (the cold-start rule in familySlotsFrom).
func TestAColdStartWithNoReadGivesOnePlace(t *testing.T) {
	slots := familySlotsFrom(func() ([]workers.Family, error) { return nil, errors.New("database is locked") })
	if got := slots(encode.FamilyQSV); got != 1 {
		t.Errorf("cold start with the read failing = %d, want 1", got)
	}
}

// A family the person set to 0, read while the setting worked, keeps 0 through a failed read: the zero is the last
// slots, not an unset family, so the job is not sent to a family the person turned off (one place would wrongly give it
// one).
func TestAFamilySetToZeroKeepsZeroThroughAFailedRead(t *testing.T) {
	reads := []func() ([]workers.Family, error){
		func() ([]workers.Family, error) { return []workers.Family{fam("qsv", hw.FamilyOK, 0)}, nil },
		func() ([]workers.Family, error) { return nil, errors.New("database is locked") },
	}
	n := 0
	slots := familySlotsFrom(func() ([]workers.Family, error) {
		read := reads[n]
		n++
		return read()
	})
	if got := slots(encode.FamilyQSV); got != 0 {
		t.Fatalf("first read = %d, want 0", got)
	}
	if got := slots(encode.FamilyQSV); got != 0 {
		t.Errorf("after a failed read = %d, want the last 0 (not 1)", got)
	}
}
