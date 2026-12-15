// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
)

// An eight-bit source written as ten-bit tries the card's full rung first. When that rung fails at run time, the job
// finishes on the next rung (the processor decodes and uploads p010): the user's job does not fail on a card that cannot
// do it.
func TestAnEightBitTenBitOutputFallsBackWhenTheCardRungFails(t *testing.T) {
	settings := `{"format":"hevc","quality":3,"useGpu":true,"ifGpuFails":"cpu","bitDepth":10}`
	res, m, _, _ := ladderRun(t, settings, pickRungs(fullRung()), []fake.RunScript{
		failRun("[h264_qsv @ 0x55] Error while decoding stream #0:0: Invalid argument"),
		{},
	})
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("outcome = %q (%s: %s), want the processor rung to convert the file", res.Outcome, res.Reason, res.Message)
	}
	argvs := m.Argvs()
	if len(argvs) != 2 {
		t.Fatalf("ran %d encodes, want the card rung then the processor", len(argvs))
	}
	if !strings.Contains(strings.Join(argvs[0], " "), "-hwaccel qsv") {
		t.Errorf("the first attempt is not the card's full pipeline: %v", argvs[0])
	}
	second := strings.Join(argvs[1], " ")
	if strings.Contains(second, "-hwaccel qsv") {
		t.Errorf("the fallback still decodes on the card: %v", argvs[1])
	}
	if !strings.Contains(second, "main10") {
		t.Errorf("the fallback does not write ten bits: %v", argvs[1])
	}
}
