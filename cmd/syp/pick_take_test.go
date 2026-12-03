// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// Two jobs picked in one window: the first has not yet taken its place, so the second picker must not be handed the
// same single NVENC place. Before the pick and the take were one step, both got NVENC, and the loser waited in TakeSlot
// while QSV had a free place.
func TestTwoPicksInOneWindowDoNotShareTheLastPlace(t *testing.T) {
	fams := []workers.Family{fam("nvenc", hw.FamilyOK, 1), fam("qsv", hw.FamilyOK, 1), fam("cpu", hw.FamilyOK, 0)}
	pick := pickerOf(t, cardAnswer(t, []string{"nvenc", "qsv"}, nil), fams)
	first, err := pick(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(first.Rungs) == 0 || first.Rungs[0].Family != encode.FamilyNVENC {
		t.Fatalf("first pick = %+v (%v), want NVIDIA", first, err)
	}
	second, err := pick(flow.Want{Codec: encode.CodecHEVC})
	if err != nil || len(second.Rungs) == 0 || second.Rungs[0].Family != encode.FamilyQSV {
		t.Fatalf("second pick = %+v (%v), want Intel Quick Sync while NVIDIA's one place is claimed by the first", second, err)
	}
}
