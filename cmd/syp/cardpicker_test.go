// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The built-in worker's picker walks the person's encoder order (the encoders API doc): the first family with a free
// place and a rung takes the job, a failing family gets nothing, the processor family means the processor, and when
// no family in the list can take the job the card's own order answers with every reason it can give.

// fam is one family as workers.Resolve lists it.
func fam(family, status string, slots int) workers.Family {
	return workers.Family{FamilyReport: hw.FamilyReport{Family: family, Status: status}, Slots: slots}
}

// cardAnswer is a finished pass where each named family has a working HEVC encoder, and codec carries one failure per
// family with its reason.
func cardAnswer(t *testing.T, hevc []string, failures map[string]string) hw.Answer {
	t.Helper()
	var inv hw.Inventory
	var devs []hw.DeviceRecord
	for _, family := range hevc {
		c := hw.Candidate{Encoder: "hevc_" + family, Family: encode.Family(family), Codec: "hevc",
			Device: "/dev/dri/renderD128"}
		inv.Verdicts = append(inv.Verdicts, hw.Verdict{Candidate: c, Available: true})
		devs = append(devs, hw.DeviceRecord{Candidate: c, Decode: true, Scale: true, Encode10: true,
			Decode10: true, HDRSurvives: true})
	}
	// In the card's own order, the order of hevc, so a test that reads the first reason gets the same answer on
	// every run: ranging the map made the fixture's verdict order random.
	for _, family := range hevc {
		reason, failed := failures[family]
		if !failed {
			continue
		}
		inv.Verdicts = append(inv.Verdicts, hw.Verdict{
			Candidate: hw.Candidate{Encoder: "av1_" + family, Family: encode.Family(family), Codec: "av1",
				Device: "/dev/dri/renderD128"},
			Reason: reason,
		})
	}
	return hw.Answer{Inventory: inv, Devices: devs}
}

// pickerOf is cardPicker over fixed stubs. A place the picker reserves is held until the test ends: the places are one
// count for the whole process, so a test that leaves one taken would change the next test's picks.
func pickerOf(t *testing.T, answer hw.Answer, fams []workers.Family) func(flow.Want) (flow.Attempt, error) {
	t.Helper()
	base := cardPicker(func() (hw.Answer, bool) { return answer, true }, nil,
		func() ([]workers.Family, error) { return fams, nil })
	return func(want flow.Want) (flow.Attempt, error) {
		got, err := base(want)
		if got.Slot != nil {
			slot := got.Slot
			t.Cleanup(slot.Release)
		}
		return got, err
	}
}

// The first family in the person's order takes the job, and once its places are full the next one with a place does.
func TestCardPickerWalksTheOrderToAFreePlace(t *testing.T) {
	fams := []workers.Family{fam("nvenc", hw.FamilyOK, 2), fam("qsv", hw.FamilyOK, 1), fam("cpu", hw.FamilyOK, 0)}
	pick := pickerOf(t, cardAnswer(t, []string{"nvenc", "qsv"}, nil), fams)
	got, err := pick(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(got.Rungs) == 0 || got.Rungs[0].Family != encode.FamilyNVENC {
		t.Fatalf("first pick = %+v (%v), want NVIDIA first in the order", got, err)
	}
	// NVENC's two places are taken: the order moves on to QSV's one.
	first, err := hw.TakeSlot(context.Background(), "nvenc", -1)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := hw.TakeSlot(context.Background(), "nvenc", -1)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	got, err = pick(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(got.Rungs) == 0 || got.Rungs[0].Family != encode.FamilyQSV {
		t.Fatalf("pick with NVENC full = %+v (%v), want Intel Quick Sync", got, err)
	}
}

// A family whose test failed gets nothing, whatever its slots: the next family in order takes the job.
func TestCardPickerGivesAFailingFamilyNoJob(t *testing.T) {
	fams := []workers.Family{fam("nvenc", hw.FamilyFailing, 1), fam("qsv", hw.FamilyOK, 1), fam("cpu", hw.FamilyOK, 0)}
	got, err := pickerOf(t, cardAnswer(t, []string{"nvenc", "qsv"}, nil), fams)(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(got.Rungs) == 0 || got.Rungs[0].Family != encode.FamilyQSV {
		t.Fatalf("pick = %+v (%v), want Intel Quick Sync, not the failing NVIDIA", got, err)
	}
}

// The processor family with a place is the processor: the job is not given a card rung.
func TestCardPickerTakesTheProcessorsPlace(t *testing.T) {
	fams := []workers.Family{fam("qsv", hw.FamilyOK, 0), fam("cpu", hw.FamilyOK, 2)}
	got, err := pickerOf(t, cardAnswer(t, []string{"qsv"}, nil), fams)(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(got.Rungs) != 0 || got.Reason != "" {
		t.Fatalf("pick = %+v (%v), want the empty processor attempt", got, err)
	}
}

// When no family in the person's list can take the job, the card's own order answers, and its reason is not narrowed
// to the last family the order tried: the log names the card that proved another encoder.
func TestCardPickerFallsBackToTheCardsOwnReason(t *testing.T) {
	fams := []workers.Family{fam("qsv", hw.FamilyOK, 1), fam("nvenc", hw.FamilyOK, 1), fam("cpu", hw.FamilyOK, 0)}
	answer := cardAnswer(t, []string{"qsv", "nvenc"}, map[string]string{
		"qsv":   "this card has no AV1 encoder",
		"nvenc": "NVIDIA's card has no AV1 encoder",
	})
	got, err := pickerOf(t, answer, fams)(flow.Want{Codec: encode.CodecAV1})
	if err != nil || len(got.Rungs) != 0 {
		t.Fatalf("pick = %+v (%v), want no rung for AV1", got, err)
	}
	if !strings.Contains(got.Reason, "no AV1") || strings.Contains(got.Reason, "NVIDIA") {
		t.Errorf("reason = %q; want the first working family's reason, not the last family tried", got.Reason)
	}
}

// Every family off means no card rung: the card's own order must not hand the job one the person turned off, so
// the processor converts it (and the worker's live count of 0 keeps the job from being claimed at all).
func TestCardPickerTakesNoRungFromAnOffFamily(t *testing.T) {
	fams := []workers.Family{fam("qsv", hw.FamilyOK, 0), fam("cpu", hw.FamilyOK, 0)}
	got, err := pickerOf(t, cardAnswer(t, []string{"qsv"}, nil), fams)(flow.Want{Codec: encode.CodecHEVC})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rungs) != 0 {
		t.Fatalf("pick = %+v; want no card rung with every family off, not the qsv family the person turned off", got)
	}
}

// A failing family gets nothing even when it is the only one with slots: the card's own order still has its
// encoder, but the fallback must not give the job a rung on that family.
func TestCardPickerTakesNoRungFromAFailingFamily(t *testing.T) {
	// The failing family's HEVC test failed, but its h264 encoder still works: the card's own order can still
	// offer h264_nvenc, and the person's list is what keeps the job off it.
	c := hw.Candidate{Encoder: "h264_nvenc", Family: encode.FamilyNVENC, Codec: "h264", Device: "/dev/dri/renderD128"}
	answer := hw.Answer{
		Inventory: hw.Inventory{Verdicts: []hw.Verdict{{Candidate: c, Available: true}}},
		Devices: []hw.DeviceRecord{{Candidate: c, Decode: true, Scale: true, Encode10: true,
			Decode10: true, HDRSurvives: true}},
	}
	fams := []workers.Family{fam("nvenc", hw.FamilyFailing, 1), fam("cpu", hw.FamilyOK, 0)}
	got, err := pickerOf(t, answer, fams)(flow.Want{Codec: encode.CodecH264})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rungs) != 0 {
		t.Fatalf("pick = %+v; want no card rung on the failing NVIDIA family", got)
	}
}
