// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package workers

import (
	"sort"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// Per-family encoder settings (the encoders API doc): the person orders the families a worker has and gives each its
// slots. The order is the preference the scheduler walks; a family with 0 slots takes no jobs.
//
// The stored setting is one of three shapes. Custom is what the person set, kept in their order. Legacy is what
// migration 21 wrote for a worker that predates per-family settings: its old primaryEncoder, gpuSlots and files at
// once, read with today's meaning. A zero value is a new worker, which gets the doc's defaults, and a family found
// after the setting was written gets the same defaults.

const cpuFamily = string(encode.FamilyCPU)

// AnyGPU is a workflow's "any GPU" choice: a card family, but no particular one.
const AnyGPU = "gpu"

// DefaultOrder is a new worker's preference, from the doc.
var DefaultOrder = []string{
	string(encode.FamilyNVENC), string(encode.FamilyQSV), string(encode.FamilyVAAPI), string(encode.FamilyAMF), cpuFamily,
}

// Encoder is one family's setting: the family and the files it runs at once (0 to 16, 0 off).
type Encoder struct {
	Family string `json:"family"`
	Slots  int    `json:"slots"`
}

// EncoderSetting is what the workers.encoders column holds.
type EncoderSetting struct {
	// Custom is the list the person set, in their order.
	Custom []Encoder `json:"custom,omitempty"`
	// Legacy is what migration 21 wrote from the old settings. Primary is the family the old primaryEncoder named,
	// and Slots is the files at once that gpuSlots used to share.
	Legacy *LegacyEncoders `json:"legacy,omitempty"`
}

// LegacyEncoders is a worker's settings from before per-family slots, read with today's meaning.
type LegacyEncoders struct {
	Primary  string `json:"primary,omitempty"` // the old primaryEncoder's family, or "cpu"; "" for automatic
	GPUSlots int    `json:"gpuSlots"`
	Slots    int    `json:"slots"` // the old files at once
}

// Family is one family as the page lists it and the scheduler uses it: what it is, in preference order, with the
// slots it takes.
type Family struct {
	hw.FamilyReport
	Slots int
}

// Resolve is the worker's families as the page lists them, in the person's preference order: the families the worker
// found, each with its slots, and the processor always last (or first when the person put it there). A family that
// was not found is not listed. reports may be empty: a worker that never ran a test lists the processor alone.
func Resolve(set EncoderSetting, reports []hw.FamilyReport, workerSlots int) []Family {
	found := map[string]hw.FamilyReport{}
	for _, r := range reports {
		if _, ok := found[r.Family]; !ok && r.Family != "" {
			found[r.Family] = r
		}
	}
	if _, ok := found[cpuFamily]; !ok {
		found[cpuFamily] = hw.CPUReport()
	}
	order := orderFor(set, found)
	slots := slotsFor(set, found, order, workerSlots)
	out := make([]Family, 0, len(order))
	for _, fam := range order {
		out = append(out, Family{FamilyReport: found[fam], Slots: slots[fam]})
	}
	return out
}

// orderFor is the families in preference order: what the person set first, then the default order. A family found
// that the setting does not name goes after the ones it does, so a card added later is tried last.
func orderFor(set EncoderSetting, found map[string]hw.FamilyReport) []string {
	var order []string
	add := func(f string) {
		if _, ok := found[f]; !ok {
			return
		}
		for _, have := range order {
			if have == f {
				return
			}
		}
		order = append(order, f)
	}
	switch {
	case len(set.Custom) > 0:
		for _, e := range set.Custom {
			add(e.Family)
		}
	case set.Legacy != nil && set.Legacy.Primary != "":
		add(set.Legacy.Primary)
	}
	for _, f := range DefaultOrder {
		add(f)
	}
	// A family this build does not know (none today) is still listed rather than dropped.
	var extra []string
	for f := range found {
		known := false
		for _, have := range order {
			if have == f {
				known = true
				break
			}
		}
		if !known {
			extra = append(extra, f)
		}
	}
	sort.Strings(extra)
	return append(order, extra...)
}

// slotsFor gives each family its slots. The processor's count is where the doc's "today's processor share" lands: a
// legacy worker's files at once above its gpuSlots when a card works, and all of them when no card works.
func slotsFor(set EncoderSetting, found map[string]hw.FamilyReport, order []string, workerSlots int) map[string]int {
	slots := map[string]int{}
	working := firstWorkingCard(order, found)
	anyCardWorks := working != ""
	switch {
	case len(set.Custom) > 0:
		for _, e := range set.Custom {
			slots[e.Family] = e.Slots
		}
		for _, f := range order {
			if _, ok := slots[f]; !ok {
				slots[f] = newFamilySlots(f, found, anyCardWorks, workerSlots)
			}
		}
	case set.Legacy != nil:
		if working != "" {
			slots[working] = set.Legacy.GPUSlots
		}
		cpu := set.Legacy.Slots
		if anyCardWorks {
			cpu -= set.Legacy.GPUSlots
		}
		if cpu < 0 {
			cpu = 0
		}
		slots[cpuFamily] = cpu
	default:
		for _, f := range order {
			slots[f] = newFamilySlots(f, found, anyCardWorks, workerSlots)
		}
	}
	return slots
}

// newFamilySlots is the doc's default for one family: a working card family is on with one slot, and the processor is
// on with the worker's files at once only when no card works. A failing family is listed but off.
func newFamilySlots(f string, found map[string]hw.FamilyReport, anyCardWorks bool, workerSlots int) int {
	if f == cpuFamily {
		if anyCardWorks {
			return 0
		}
		return workerSlots
	}
	if found[f].Status == hw.FamilyOK {
		return 1
	}
	return 0
}

// firstWorkingCard is the card family that gets a legacy worker's gpuSlots: the first in the person's order whose test
// passed. "" when the worker has no working card.
func firstWorkingCard(order []string, found map[string]hw.FamilyReport) string {
	for _, f := range order {
		if f != cpuFamily && found[f].Status == hw.FamilyOK {
			return f
		}
	}
	return ""
}

// SumSlots is the files at once the worker runs: the sum of its families' slots, less those of a family that has not
// passed its test. Such a family keeps its saved slots in its entry, but the scheduler never gives it a job, so they
// are not files the worker can run. That is the item's read-only slots and the built-in worker's live count, so the
// two agree, and a saved change takes effect without a restart.
func SumSlots(fams []Family) int {
	n := 0
	for _, f := range fams {
		if f.Status != hw.FamilyOK {
			continue
		}
		n += f.Slots
	}
	return n
}

// PickFamily is the scheduler's choice: the family a job takes its slot on, and false when every family it may use is
// full. want is the workflow's choice: a family name, AnyGPU for "any GPU", or "" for no preference. The order is the
// person's preference, so the first family in order with a free slot wins. A family whose test failed is never
// picked, whatever its slots.
func PickFamily(fams []Family, running map[string]int, want string) (string, bool) {
	for _, f := range fams {
		switch want {
		case "":
		case AnyGPU:
			if f.Family == cpuFamily {
				continue
			}
		default:
			if f.Family != want {
				continue
			}
		}
		if f.Status != hw.FamilyOK {
			continue
		}
		if f.Slots <= running[f.Family] {
			continue
		}
		return f.Family, true
	}
	return "", false
}

// FamilyOfEncoder names the family an old primaryEncoder's value belongs to: "hevc_qsv" is qsv, "cpu" is the
// processor, and "" (automatic) is "". A name this build does not know answers "".
func FamilyOfEncoder(name string) string {
	switch {
	case name == "":
		return ""
	case name == cpuFamily:
		return cpuFamily
	case strings.HasSuffix(name, "_qsv"):
		return string(encode.FamilyQSV)
	case strings.HasSuffix(name, "_nvenc"):
		return string(encode.FamilyNVENC)
	case strings.HasSuffix(name, "_vaapi"):
		return string(encode.FamilyVAAPI)
	case strings.HasSuffix(name, "_amf"):
		return string(encode.FamilyAMF)
	}
	return ""
}
