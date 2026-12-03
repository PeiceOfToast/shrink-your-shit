// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package workers

import (
	"fmt"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// report is one family as the detector (or a paired machine) reported it.
func report(family, status string) hw.FamilyReport {
	return hw.FamilyReport{Family: family, Label: family, Status: status}
}

func shape(fams []Family) []string {
	out := []string{}
	for _, f := range fams {
		out = append(out, fmt.Sprintf("%s:%d:%s", f.Family, f.Slots, f.Status))
	}
	return out
}

func sameShape(t *testing.T, got []Family, want ...string) {
	t.Helper()
	g := shape(got)
	if fmt.Sprint(g) != fmt.Sprint(want) {
		t.Errorf("families = %v; want %v", g, want)
	}
}

func TestNewWorkerTurnsOnEveryWorkingCard(t *testing.T) {
	got := Resolve(EncoderSetting{}, []hw.FamilyReport{
		report("qsv", hw.FamilyOK), report("nvenc", hw.FamilyOK), report("cpu", hw.FamilyOK),
	}, 1)
	sameShape(t, got, "nvenc:1:ok", "qsv:1:ok", "cpu:0:ok")
}

func TestNewWorkerWithoutACardGivesTheProcessorItsFilesAtOnce(t *testing.T) {
	got := Resolve(EncoderSetting{}, []hw.FamilyReport{
		report("qsv", hw.FamilyFailing), report("cpu", hw.FamilyOK),
	}, 3)
	sameShape(t, got, "qsv:0:failing", "cpu:3:ok")
}

func TestLegacyPrimaryFamilyGoesFirst(t *testing.T) {
	set := EncoderSetting{Legacy: &LegacyEncoders{Primary: "qsv", GPUSlots: 2, Slots: 5}}
	got := Resolve(set, []hw.FamilyReport{
		report("nvenc", hw.FamilyOK), report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK),
	}, 5)
	sameShape(t, got, "qsv:2:ok", "nvenc:0:ok", "cpu:3:ok")
}

func TestLegacyProcessorFirst(t *testing.T) {
	set := EncoderSetting{Legacy: &LegacyEncoders{Primary: "cpu", GPUSlots: 0, Slots: 2}}
	got := Resolve(set, []hw.FamilyReport{
		report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK),
	}, 2)
	sameShape(t, got, "cpu:2:ok", "qsv:0:ok")
}

// gpuSlots goes to the first card family that works, not to one whose test failed.
func TestLegacyGPUSlotsGoToTheFirstWorkingCard(t *testing.T) {
	set := EncoderSetting{Legacy: &LegacyEncoders{GPUSlots: 1, Slots: 3}}
	got := Resolve(set, []hw.FamilyReport{
		report("nvenc", hw.FamilyFailing), report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK),
	}, 3)
	sameShape(t, got, "nvenc:0:failing", "qsv:1:ok", "cpu:2:ok")
}

func TestLegacyWorkerWithNoCardKeepsItsFilesAtOnceOnTheProcessor(t *testing.T) {
	set := EncoderSetting{Legacy: &LegacyEncoders{GPUSlots: 1, Slots: 4}}
	got := Resolve(set, []hw.FamilyReport{report("cpu", hw.FamilyOK)}, 4)
	sameShape(t, got, "cpu:4:ok")
}

// What the person set is kept in their order; a card found later is added after it, with a new worker's default.
func TestCustomSettingsKeepThePersonsOrder(t *testing.T) {
	set := EncoderSetting{Custom: []Encoder{{Family: "qsv", Slots: 2}, {Family: "cpu", Slots: 1}}}
	got := Resolve(set, []hw.FamilyReport{
		report("nvenc", hw.FamilyOK), report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK),
	}, 3)
	sameShape(t, got, "qsv:2:ok", "cpu:1:ok", "nvenc:1:ok")
}

func TestSumSlots(t *testing.T) {
	fams := []Family{
		{FamilyReport: report("nvenc", hw.FamilyOK), Slots: 2},
		{FamilyReport: report("cpu", hw.FamilyOK), Slots: 1},
		{FamilyReport: report("qsv", hw.FamilyOK), Slots: 0},
	}
	if got := SumSlots(fams); got != 3 {
		t.Errorf("SumSlots = %d; want 3", got)
	}
}

// A family that failed or never passed its test keeps its saved slots in its entry, for the page to show, but its
// slots are not files the worker can run: the scheduler never gives it a job.
func TestSumSlotsLeavesOutAFamilyThatDidNotPassItsTest(t *testing.T) {
	fams := []Family{
		{FamilyReport: report("nvenc", hw.FamilyFailing), Slots: 2},
		{FamilyReport: report("qsv", hw.FamilyUntested), Slots: 4},
		{FamilyReport: report("cpu", hw.FamilyOK), Slots: 1},
	}
	if got := SumSlots(fams); got != 1 {
		t.Errorf("SumSlots = %d; want 1 (only the family that passed its test)", got)
	}
	if fams[0].Slots != 2 || fams[1].Slots != 4 {
		t.Errorf("the entries lost their saved slots: %+v", fams)
	}
}

func TestFamilyOfEncoder(t *testing.T) {
	for name, want := range map[string]string{
		"hevc_qsv": "qsv", "h264_nvenc": "nvenc", "av1_vaapi": "vaapi", "hevc_amf": "amf",
		"cpu": "cpu", "": "", "libx265": "",
	} {
		if got := FamilyOfEncoder(name); got != want {
			t.Errorf("FamilyOfEncoder(%q) = %q; want %q", name, got, want)
		}
	}
}

// pick is the scheduler's choice given what is running. The order is the preference; a family at its slots is
// passed over, and a family whose test failed is never picked whatever its slots.
func pickShape(t *testing.T, want string, fams []Family, running map[string]int) string {
	t.Helper()
	got, ok := PickFamily(fams, running, want)
	if !ok {
		return ""
	}
	return got
}

func schedFamilies() []Family {
	return []Family{
		{FamilyReport: report("nvenc", hw.FamilyOK), Slots: 2},
		{FamilyReport: report("qsv", hw.FamilyOK), Slots: 1},
		{FamilyReport: report("cpu", hw.FamilyOK), Slots: 0},
	}
}

func TestPickFamilyWalksTheOrderToAFreeSlot(t *testing.T) {
	fams := schedFamilies()
	if got := pickShape(t, "", fams, map[string]int{}); got != "nvenc" {
		t.Errorf("pick with nothing running = %q; want the first family", got)
	}
	if got := pickShape(t, "", fams, map[string]int{"nvenc": 1}); got != "nvenc" {
		t.Errorf("pick with one NVENC slot free = %q; want nvenc", got)
	}
	if got := pickShape(t, "", fams, map[string]int{"nvenc": 2}); got != "qsv" {
		t.Errorf("pick with NVENC full = %q; want qsv", got)
	}
	if got := pickShape(t, "", fams, map[string]int{"nvenc": 2, "qsv": 1}); got != "" {
		t.Errorf("pick with every card full and no processor slots = %q; want none", got)
	}
}

func TestPickFamilyNeverPicksAFailingFamily(t *testing.T) {
	fams := []Family{
		{FamilyReport: report("nvenc", hw.FamilyFailing), Slots: 2},
		{FamilyReport: report("qsv", hw.FamilyOK), Slots: 1},
		{FamilyReport: report("cpu", hw.FamilyOK), Slots: 1},
	}
	if got := pickShape(t, "", fams, map[string]int{}); got != "qsv" {
		t.Errorf("pick = %q; want qsv, not the failing NVENC", got)
	}
}

func TestPickFamilyWorkflowChoiceWins(t *testing.T) {
	fams := schedFamilies()
	if got := pickShape(t, "qsv", fams, map[string]int{}); got != "qsv" {
		t.Errorf("named qsv = %q; want qsv even though nvenc is first", got)
	}
	if got := pickShape(t, "qsv", fams, map[string]int{"qsv": 1}); got != "" {
		t.Errorf("named qsv when full = %q; want none, not another family", got)
	}
	if got := pickShape(t, AnyGPU, fams, map[string]int{"nvenc": 2, "qsv": 1}); got != "" {
		t.Errorf("any GPU when the cards are full = %q; want none, not the processor", got)
	}
	if got := pickShape(t, AnyGPU, fams, map[string]int{"nvenc": 2}); got != "qsv" {
		t.Errorf("any GPU = %q; want qsv", got)
	}
	if got := pickShape(t, "cpu", fams, map[string]int{}); got != "" {
		t.Errorf("named cpu with no processor slots = %q; want none", got)
	}
}
