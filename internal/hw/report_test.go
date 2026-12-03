// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"testing"

	encode "github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// verdict is one test's answer, with the reason a failing one carries.
func verdict(encoder string, family encode.Family, codec string, device string, ok bool, reason string) Verdict {
	return Verdict{Candidate: Candidate{Encoder: encoder, Family: family, Codec: codec, Device: device},
		Available: ok, Reason: reason}
}

func TestReportsGroupTestResultsByFamily(t *testing.T) {
	device := "/dev/dri/renderD128"
	got := Reports(Inventory{Verdicts: []Verdict{
		verdict("hevc_qsv", encode.FamilyQSV, "hevc", device, true, ""),
		verdict("h264_qsv", encode.FamilyQSV, "h264", device, false, "the encoder stopped"),
	}})
	want := []FamilyReport{
		{Family: "qsv", Label: "Intel Quick Sync", Device: device, Status: FamilyOK, Codecs: []CodecReport{
			{Name: "hevc_qsv", OK: true},
			{Name: "h264_qsv", OK: false},
		}},
		cpuReport(),
	}
	if !sameReports(got, want) {
		t.Errorf("reports = %+v; want %+v", got, want)
	}
}

// A family is ok only when its HEVC encoder passed; a failing HEVC encoder is the family's reason.
func TestReportsStatusComesFromTheHEVCEncoder(t *testing.T) {
	device := "/dev/dri/renderD128"
	got := Reports(Inventory{Verdicts: []Verdict{
		verdict("hevc_qsv", encode.FamilyQSV, "hevc", device, false, "the encoder stopped"),
		verdict("h264_qsv", encode.FamilyQSV, "h264", device, true, ""),
	}})
	if len(got) != 2 || got[0].Family != "qsv" {
		t.Fatalf("reports = %+v; want the Intel family and the processor", got)
	}
	if got[0].Status != FamilyFailing || got[0].Reason != "the encoder stopped" {
		t.Errorf("status = %q reason = %q; want failing and the HEVC test's reason", got[0].Status, got[0].Reason)
	}
}

// A family the machine does not have is left out; the processor is always there.
func TestReportsLeaveOutFamiliesTheMachineDoesNotHave(t *testing.T) {
	noCard := Verdict{Candidate: Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc"},
		Reason: "this computer has no NVIDIA card", NoDevice: true}
	got := Reports(Inventory{Verdicts: []Verdict{noCard}})
	if len(got) != 1 || got[0].Family != "cpu" {
		t.Errorf("reports = %+v; want the processor alone", got)
	}
	if got := Reports(Inventory{}); len(got) != 1 || got[0].Family != "cpu" {
		t.Errorf("reports before a pass = %+v; want the processor alone", got)
	}
}

// Two cards of one family are one entry: the card in use, and the other said to be unused.
func TestReportsNameOneCardPerFamily(t *testing.T) {
	got := Reports(Inventory{Verdicts: []Verdict{
		{Candidate: Candidate{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Codec: "hevc", Device: "/dev/dri/renderD128", Vendor: "0x1002"}, Available: true},
		{Candidate: Candidate{Encoder: "hevc_vaapi", Family: encode.FamilyVAAPI, Codec: "hevc", Device: "/dev/dri/renderD129", Vendor: "0x1002"}, Available: true},
	}})
	if len(got) != 2 || got[0].Family != "vaapi" {
		t.Fatalf("reports = %+v; want one VA-API family and the processor", got)
	}
	if got[0].Label != "AMD VA-API" {
		t.Errorf("label = %q; want the card's own name for VA-API", got[0].Label)
	}
	if want := "/dev/dri/renderD128 (+1 more card, not used)"; got[0].Device != want {
		t.Errorf("device = %q; want %q", got[0].Device, want)
	}
}

// The families come in the preference order the doc gives them, whatever order the tests ran in.
func TestReportsKeepTheDefaultOrder(t *testing.T) {
	qsv := Verdict{Candidate: Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}, Available: true}
	nvenc := Verdict{Candidate: Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc", Device: "/dev/nvidia0"}, Available: true}
	got := Reports(Inventory{Verdicts: []Verdict{qsv, nvenc}})
	if len(got) != 3 || got[0].Family != "nvenc" || got[1].Family != "qsv" || got[2].Family != "cpu" {
		t.Errorf("reports = %+v; want nvenc, qsv, cpu", got)
	}
}

func cpuReport() FamilyReport {
	return FamilyReport{Family: "cpu", Label: "CPU (x265)", Status: FamilyOK, Codecs: []CodecReport{
		{Name: "libx265", OK: true}, {Name: "libx264", OK: true}, {Name: "libsvtav1", OK: true},
	}}
}

func sameReports(a, b []FamilyReport) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Family != b[i].Family || a[i].Label != b[i].Label || a[i].Device != b[i].Device ||
			a[i].Status != b[i].Status || a[i].Reason != b[i].Reason || len(a[i].Codecs) != len(b[i].Codecs) {
			return false
		}
		for j := range a[i].Codecs {
			if a[i].Codecs[j] != b[i].Codecs[j] {
				return false
			}
		}
	}
	return true
}
