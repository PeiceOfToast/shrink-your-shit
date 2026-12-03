// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"fmt"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
)

// The families a worker reports, in the order a new worker prefers them (the encoders API doc's default order). The
// processor is always last and always there.
const (
	FamilyOK       = "ok"
	FamilyFailing  = "failing"
	FamilyUntested = "untested"
)

// FamilyReport is one encoder family as a worker lists it: its name, the card it uses, whether its HEVC encoder passed
// and why not, and its codecs. It is what a paired machine sends the server on pairing and each heartbeat, and what
// the worker page shows. The slots it takes are the worker's own setting, added to this by workers.Resolve.
type FamilyReport struct {
	Family string        `json:"family"`
	Label  string        `json:"label"`
	Device string        `json:"device,omitempty"`
	Status string        `json:"status"`
	Reason string        `json:"reason,omitempty"`
	Codecs []CodecReport `json:"codecs"`
}

// CodecReport is one codec's encoder in a family: the ffmpeg encoder's name and whether its test passed.
type CodecReport struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

// Reports is one pass as the worker page lists it: one entry per family the machine has, in the default preference
// order, with the processor last. A family every candidate answered NoDevice for is not a family the machine has, so
// it is left out. For each family the HEVC test decides ok or failing, and its reason is the one shown; the other
// codecs are listed with their own results.
func Reports(inv Inventory) []FamilyReport {
	byFamily := map[string][]Verdict{}
	for _, v := range inv.Verdicts {
		byFamily[string(v.Family)] = append(byFamily[string(v.Family)], v)
	}
	var out []FamilyReport
	for _, family := range []string{
		string(encode.FamilyNVENC), string(encode.FamilyQSV), string(encode.FamilyVAAPI), string(encode.FamilyAMF),
	} {
		vs := byFamily[family]
		if !hasCard(vs) {
			continue
		}
		out = append(out, reportOf(family, vs))
	}
	return append(out, CPUReport())
}

// CPUReport is the processor's entry: it is always listed and always works, whatever the card tests said.
func CPUReport() FamilyReport {
	var codecs []CodecReport
	for _, codec := range []encode.Codec{encode.CodecHEVC, encode.CodecH264, encode.CodecAV1} {
		if name, ok := encode.CPUEncoder(codec); ok {
			codecs = append(codecs, CodecReport{Name: name, OK: true})
		}
	}
	return FamilyReport{Family: string(encode.FamilyCPU), Label: FamilyLabel(string(encode.FamilyCPU), ""),
		Status: FamilyOK, Codecs: codecs}
}

// FamilyLabel is the plain name the doc gives each family. VA-API is named for the card behind it when the pass saw
// the vendor.
func FamilyLabel(family, vendor string) string {
	switch family {
	case string(encode.FamilyNVENC):
		return "NVIDIA NVENC"
	case string(encode.FamilyQSV):
		return "Intel Quick Sync"
	case string(encode.FamilyVAAPI):
		switch vendor {
		case vendorIntel:
			return "Intel VA-API"
		case vendorAMD:
			return "AMD VA-API"
		}
		return "VA-API"
	case string(encode.FamilyAMF):
		return "AMD AMF"
	case string(encode.FamilyCPU):
		return "CPU (x265)"
	}
	return family
}

// hasCard says whether the pass met a card for the family: one candidate that was not answered NoDevice.
func hasCard(vs []Verdict) bool {
	for _, v := range vs {
		if !v.NoDevice {
			return true
		}
	}
	return false
}

// reportOf builds one family's entry from its candidates.
func reportOf(family string, vs []Verdict) FamilyReport {
	r := FamilyReport{Family: family, Label: FamilyLabel(family, vendorOf(vs)), Device: deviceOf(vs), Status: FamilyUntested}
	for _, v := range vs {
		if v.Codec != string(encode.CodecHEVC) || v.NoDevice {
			continue
		}
		if v.Available {
			r.Status = FamilyOK
		} else {
			r.Status, r.Reason = FamilyFailing, v.Reason
		}
		break
	}
	for _, codec := range []string{string(encode.CodecHEVC), string(encode.CodecH264), string(encode.CodecAV1)} {
		name, ok, any := "", false, false
		for _, v := range vs {
			if v.Codec != codec || v.NoDevice {
				continue
			}
			any = true
			if name == "" {
				name = v.Encoder
			}
			if v.Available {
				name, ok = v.Encoder, true
				break
			}
		}
		if any {
			r.Codecs = append(r.Codecs, CodecReport{Name: name, OK: ok})
		}
	}
	return r
}

// deviceOf names the card the family uses: the first one the pass met, and how many others of the family were found
// but are not used.
func deviceOf(vs []Verdict) string {
	first := ""
	seen := map[string]bool{}
	for _, v := range vs {
		if v.NoDevice || v.Device == "" {
			continue
		}
		if first == "" {
			first = v.Device
		}
		seen[v.Device] = true
	}
	if len(seen) <= 1 {
		return first
	}
	word := "cards"
	if len(seen) == 2 {
		word = "card"
	}
	return fmt.Sprintf("%s (+%d more %s, not used)", first, len(seen)-1, word)
}

// vendorOf is the PCI vendor of the first card the pass met for the family, for naming VA-API's card.
func vendorOf(vs []Verdict) string {
	for _, v := range vs {
		if !v.NoDevice && v.Vendor != "" {
			return v.Vendor
		}
	}
	return ""
}
