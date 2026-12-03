// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package encode

import (
	"errors"
	"strings"
	"testing"
)

// An eight-bit source written as ten-bit runs the full card pipeline on QSV and VA-API: the decoder's eight-bit frames
// convert to p010 on the card in the same filter as any scale, and the main10 encoder opens on them. Ten bits in and
// eight out stays refused, and NVENC stays hybrid.
func TestAnEightBitSourceWithATenBitOutputConvertsOnTheCard(t *testing.T) {
	for _, f := range cardFamilies {
		if f.family == FamilyNVENC {
			continue
		}
		for _, scale := range []Scale{{}, {Height: 1080}} {
			plan := basePlan(CodecHEVC)
			plan.Video.BitDepth = Depth10
			plan.Video.Scale = scale
			info := baseInfo()
			if !FullPipelineOK(plan, info.Video[0]) {
				t.Fatalf("%s scale %d: FullPipelineOK = false for 8 in and 10 out; the picker would not offer the card", f.name, scale.Height)
			}
			res := buildOK(t, plan, info, fullRung(f.family, CodecHEVC, f.device))
			vf, _ := flagValue(res.Argv, "-vf:v:0")
			if !strings.Contains(vf, "format=p010") {
				t.Errorf("%s scale %d: filter %q does not convert to p010 on the card", f.name, scale.Height, vf)
			}
			if v, _ := flagValue(res.Argv, "-profile:v:0"); v != "main10" {
				t.Errorf("%s scale %d: profile = %q, want main10", f.name, scale.Height, v)
			}
		}
	}
}

func TestTenBitToEightStaysOffTheCardAndNVENCStaysHybrid(t *testing.T) {
	ten := goldenInfo(10, "bt709")
	plan := basePlan(CodecHEVC)
	plan.Video.BitDepth = Depth8
	for _, f := range cardFamilies {
		if f.family == FamilyNVENC {
			continue
		}
		if FullPipelineOK(plan, ten.Video[0]) {
			t.Errorf("%s: FullPipelineOK = true for 10 in and 8 out; the card must not take that change", f.name)
		}
		if _, err := Build(plan, ten, fullRung(f.family, CodecHEVC, f.device)); !errors.Is(err, ErrRungNotBuilt) {
			t.Errorf("%s: 10 to 8 error = %v, want the full pipeline refused", f.name, err)
		}
	}
	plan8to10 := basePlan(CodecHEVC)
	plan8to10.Video.BitDepth = Depth10
	if _, err := Build(plan8to10, baseInfo(), fullRung(FamilyNVENC, CodecHEVC, "")); !errors.Is(err, ErrRungNotBuilt) {
		t.Errorf("nvenc 8 to 10 full pipeline: error = %v, want refused (NVENC is hybrid)", err)
	}
}

// NVENC is hybrid: its encoder takes frames the processor decoded, so an eight-bit source written as ten-bit is refused
// on the card's full rung and still converts on the hybrid rung.
func TestNVENCRefusesEightToTenOnTheCard(t *testing.T) {
	plan := basePlan(CodecHEVC)
	plan.Video.BitDepth = Depth10
	if _, err := Build(plan, baseInfo(), fullRung(FamilyNVENC, CodecHEVC, "")); !errors.Is(err, ErrRungNotBuilt) {
		t.Errorf("nvenc full rung 8 to 10: error = %v, want ErrRungNotBuilt", err)
	}
	buildOK(t, plan, baseInfo(), cardRung(FamilyNVENC, CodecHEVC, ""))
}
