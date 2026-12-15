// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"context"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The built-in worker's files at once is the number the Workers page shows (dev-review's delta at ae61c07f): the sum
// of its families' slots, resolved from the same saved list and the same detector pass the page reads, so a default
// install with two working card families runs two files and a worker from before per-family settings keeps its own.

// openWorkerStore is a migrated store with the built-in worker row migration 13 creates.
func openWorkerStore(t *testing.T) *workers.Store {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	return workers.Open(db)
}

// openWorkerStoreOn is openWorkerStore over a database the caller opened and migrated.
func openWorkerStoreOn(t *testing.T, db *store.DB) *workers.Store {
	t.Helper()
	return workers.Open(db)
}

// twoCards is NVENC and QSV both passing their test, as a machine with both cards working reports them.
func twoCards() []hw.FamilyReport {
	return []hw.FamilyReport{
		{Family: "nvenc", Status: hw.FamilyOK},
		{Family: "qsv", Status: hw.FamilyOK},
		{Family: "cpu", Status: hw.FamilyOK},
	}
}

// TestAWorkerWithNoSavedListRunsTheSumThePageShows is dev-review's probe: the built-in worker has no saved list, so
// both counts come from the families the detector found. With NVENC and QSV working the page shows two files at once,
// and the worker must run two. Red at ae61c07f: the worker took the row's one while the page summed the families.
func TestAWorkerWithNoSavedListRunsTheSumThePageShows(t *testing.T) {
	w := workers.Worker{Slots: 1}
	reports := twoCards()
	page := workers.SumSlots(workers.Resolve(w.Encoders, reports, w.Slots))
	if page != 2 {
		t.Fatalf("the page shows %d files at once; the fixture wants 2", page)
	}
	if got := configuredSlots(w, reports); got != page {
		t.Errorf("the worker runs %d files at once while the page shows %d", got, page)
	}
}

// TestAMigratedRowsLegacySettingFollowsThePage: a worker whose old settings were changed keeps a legacy setting from
// migration 21, and its one file at once stands even with two working cards (the legacy meaning: one card family, the
// rest of the files on the processor). The worker still agrees with the page. A fresh install's built-in row is at the
// defaults and has no legacy setting (TestFreshInstallTakesTheNewWorkerDefaults), so this test gives the row the
// setting a changed row would have.
func TestAMigratedRowsLegacySettingFollowsThePage(t *testing.T) {
	wk := openWorkerStore(t)
	ctx := context.Background()
	local, err := wk.Get(ctx, workers.LocalID)
	if err != nil {
		t.Fatal(err)
	}
	local.Encoders = workers.EncoderSetting{Legacy: &workers.LegacyEncoders{Primary: "qsv", GPUSlots: 1, Slots: 1}}
	if err := wk.Save(ctx, local); err != nil {
		t.Fatal(err)
	}
	if local, err = wk.Get(ctx, workers.LocalID); err != nil {
		t.Fatal(err)
	}
	if local.Encoders.Legacy == nil {
		t.Fatalf("the row has no legacy setting after Save (%+v)", local.Encoders)
	}
	reports := twoCards()
	page := workers.SumSlots(workers.Resolve(local.Encoders, reports, local.Slots))
	if got := configuredSlots(local, reports); got != page {
		t.Errorf("the worker runs %d files at once while the page shows %d", got, page)
	}
}

// TestAFailingFamilyKeepsItsSavedSlotsButNotTheSum: a saved list whose family failed its test keeps its entry's slots
// for the page to show, but the files at once leave it out, since the scheduler never gives a failed family a job.
func TestAFailingFamilyKeepsItsSavedSlotsButNotTheSum(t *testing.T) {
	w := workers.Worker{Slots: 1, Encoders: workers.EncoderSetting{Custom: []workers.Encoder{
		{Family: "nvenc", Slots: 2}, {Family: "qsv", Slots: 1}, {Family: "cpu", Slots: 1},
	}}}
	reports := []hw.FamilyReport{
		{Family: "nvenc", Status: hw.FamilyFailing},
		{Family: "qsv", Status: hw.FamilyOK},
		{Family: "cpu", Status: hw.FamilyOK},
	}
	fams := workers.Resolve(w.Encoders, reports, w.Slots)
	for _, f := range fams {
		if f.Family == "nvenc" && f.Slots != 2 {
			t.Fatalf("the failed family's entry has %d slots; the page keeps the 2 the person saved", f.Slots)
		}
	}
	page := workers.SumSlots(fams)
	if page != 2 {
		t.Fatalf("the page shows %d files at once; the failed family's 2 slots must not count", page)
	}
	if got := configuredSlots(w, reports); got != page {
		t.Errorf("the worker runs %d files at once while the page shows %d", got, page)
	}
}

// TestALegacyWorkerWithNoCardRunsItsFilesAtOnce keeps the no-card case green: a worker that never found a working
// card resolves to its processor alone, at the files at once the row carries.
func TestALegacyWorkerWithNoCardRunsItsFilesAtOnce(t *testing.T) {
	w := workers.Worker{Slots: 3, Encoders: workers.EncoderSetting{Legacy: &workers.LegacyEncoders{GPUSlots: 1, Slots: 3}}}
	if got := configuredSlots(w, nil); got != 3 {
		t.Errorf("a worker with no card and 3 files at once runs %d; want 3", got)
	}
}
