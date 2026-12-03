package hw

import (
	"context"
	"slices"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
)

// A HEVC QSV card whose default mode passes (gen9) is proved once, with no low-power flag anywhere.
func TestGen9HEVCQSVPassesInDefaultModeWithoutLowPower(t *testing.T) {
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	m := &fake.Media{
		Runs:   []fake.RunScript{{}},
		Probes: map[string]media.Info{outFor(dir, c): {Video: []media.VideoTrack{{Codec: "hevc", Encoder: "Lavc61.3.100 hevc_qsv"}}}},
	}
	v := ProveOn(context.Background(), m, dir, c, false)
	if !v.Available || v.LowPower {
		t.Fatalf("verdict = %+v; want available in default mode", v)
	}
	if n := len(m.Argvs()); n != 1 {
		t.Errorf("ffmpeg ran %d times; want 1 (no retry when the default mode passes)", n)
	}
}

// A HEVC QSV card that fails in default mode and passes in low-power mode (Gen12) is available, in low-power mode,
// and its low-power test carries -low_power:v:0 1 where the default test did not.
func TestGen12HEVCQSVFallsBackToLowPower(t *testing.T) {
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	m := &fake.Media{
		Runs:   []fake.RunScript{{Err: errString("ffmpeg exited with code 187: Error initializing an encoder")}, {}},
		Probes: map[string]media.Info{outFor(dir, c): {Video: []media.VideoTrack{{Codec: "hevc", Encoder: "Lavc61.3.100 hevc_qsv"}}}},
	}
	v := ProveOn(context.Background(), m, dir, c, false)
	if !v.Available || !v.LowPower {
		t.Fatalf("verdict = %+v; want available in low-power mode", v)
	}
	argvs := m.Argvs()
	if len(argvs) != 2 {
		t.Fatalf("ffmpeg ran %d times; want 2 (default, then low-power)", len(argvs))
	}
	if slices.Contains(argvs[0], "-low_power:v:0") {
		t.Errorf("default test carries the low-power flag: %v", argvs[0])
	}
	if !slices.Contains(argvs[1], "-low_power:v:0") {
		t.Errorf("low-power test lacks the flag: %v", argvs[1])
	}
}

// A card that fails both modes keeps the default mode's answer, with no low-power flag.
func TestQSVHEVCFailingBothModesKeepsTheDefaultAnswer(t *testing.T) {
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	m := &fake.Media{Runs: []fake.RunScript{{Err: errString("Error creating a MFX session: -9")}}}
	v := ProveOn(context.Background(), m, dir, c, false)
	if v.Available || v.LowPower {
		t.Fatalf("verdict = %+v; want not available, not low-power", v)
	}
	if v.Reason != qsvNoRuntime {
		t.Errorf("reason = %q; want the default mode's reason %q", v.Reason, qsvNoRuntime)
	}
	if n := len(m.Argvs()); n != 2 {
		t.Errorf("ffmpeg ran %d times; want 2 (default, then low-power)", n)
	}
}

// H.264 and the other families never retry in low-power mode.
func TestOnlyQSVHEVCRetriesInLowPower(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []Candidate{
		{Encoder: "h264_qsv", Family: encode.FamilyQSV, Codec: "h264", Device: "/dev/dri/renderD128"},
		{Encoder: "av1_qsv", Family: encode.FamilyQSV, Codec: "av1", Device: "/dev/dri/renderD128"},
	} {
		m := &fake.Media{Runs: []fake.RunScript{{Err: errString("Error creating a MFX session: -9")}}}
		ProveOn(context.Background(), m, dir, c, false)
		if n := len(m.Argvs()); n != 1 {
			t.Errorf("%s ran %d times; want 1 (no low-power retry)", c.Encoder, n)
		}
	}
}

// The low-power mode the probe proved reaches every QSV card rung the pick offers, full pipeline and hybrid alike.
func TestPickCarriesTheLowPowerModeToEveryCardRung(t *testing.T) {
	d := device(encode.FamilyQSV, "hevc", func(d *DeviceRecord) { d.LowPower = true })
	got := Pick(Inventory{Verdicts: []Verdict{available(d)}}, []DeviceRecord{d},
		Need{Codec: encode.CodecHEVC, FullOK: true})
	if len(got.Rungs) == 0 {
		t.Fatal("no card rung")
	}
	for i, r := range got.Rungs {
		if r.Family == encode.FamilyQSV && !r.LowPower {
			t.Errorf("rung %d (%s, decode %q) lost the low-power mode", i, r.Encoder, r.Decode)
		}
	}
}
