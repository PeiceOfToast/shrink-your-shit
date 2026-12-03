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

// The probe's own encodes carry the low-power flag exactly when the candidate is low-power: the scale step, the
// 10-bit step and the HDR step. Without it a Gen12 card fails those steps, and the picker drops the full pipeline and
// the 10-bit and HDR rungs with no test saying why.
func TestProbeEncodeStepsCarryTheLowPowerFlag(t *testing.T) {
	steps := map[string]func(Candidate) []string{
		"scale":  func(c Candidate) []string { return scaleArgs(c, "clip.mkv", "out.mkv") },
		"10-bit": func(c Candidate) []string { return encode10Args(c, "clip.mkv", "out.mkv") },
		"HDR":    func(c Candidate) []string { return hdrEncodeArgs(c, "src.mkv", "out.mkv") },
	}
	low := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128", LowPower: true}
	def := low
	def.LowPower = false
	for name, build := range steps {
		if i := slices.Index(build(low), "-low_power:v:0"); i < 0 || build(low)[i+1] != "1" {
			t.Errorf("%s step of a low-power candidate lacks -low_power:v:0 1: %v", name, build(low))
		}
		if slices.Contains(build(def), "-low_power:v:0") {
			t.Errorf("%s step of a default candidate carries -low_power:v:0: %v", name, build(def))
		}
	}
}

// failDefaultQSV is a media whose HEVC QSV encodes fail unless they carry -low_power:v:0, the way a Gen12 card
// behaves. It records every argv, so a test can see which steps carried the flag.
type failDefaultQSV struct {
	*fake.Media
	failDefault bool
	seen        [][]string
}

func (m *failDefaultQSV) Run(ctx context.Context, argv []string, onProgress func(media.Progress)) (media.Result, error) {
	m.seen = append(m.seen, argv)
	if m.failDefault && slices.Contains(argv, "hevc_qsv") && !slices.Contains(argv, "-low_power:v:0") {
		return media.Result{}, errString("ffmpeg exited with code 187: Error initializing an encoder")
	}
	return m.Media.Run(ctx, argv, onProgress)
}

// The detector's pass probes the low-power candidate it proved, so the record it keeps has the mode, and its scale and
// 10-bit steps pass with the flag. If the detector probed the default candidate instead, those steps would fail.
func TestDetectorProbesTheLowPowerModeIntoItsDeviceRecord(t *testing.T) {
	answerHDR(t, media.HDR{MasteringDisplay: true, ContentLight: true})
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	base := probeMedia(dir, c, 240, "Lavc61.3.100 hevc_qsv")
	base.Probes[outFor(dir, c)] = media.Info{Video: []media.VideoTrack{{Codec: "hevc", Encoder: "Lavc61.3.100 hevc_qsv"}}}
	m := &failDefaultQSV{Media: base, failDefault: true}
	d := NewDetector(m, dir, []Candidate{c}, nil).WithDevices()
	d.runPass(context.Background(), "", "", nil, nil)
	if len(d.cur.Devices) != 1 {
		t.Fatalf("device records = %d; want 1", len(d.cur.Devices))
	}
	rec := d.cur.Devices[0]
	if !rec.LowPower || !rec.Scale || !rec.Encode10 || !rec.HDRSurvives {
		t.Fatalf("record = %+v; want low-power, with scale, 10-bit and HDR passed", rec)
	}
}

// A card that passes in default mode (gen9) is probed in default mode on every step: no retry, and no low-power flag
// in any argv the pass ran.
func TestDetectorDefaultQSVPassHasNoLowPowerAnywhere(t *testing.T) {
	answerHDR(t, media.HDR{MasteringDisplay: true, ContentLight: true})
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	base := probeMedia(dir, c, 240, "Lavc61.3.100 hevc_qsv")
	base.Probes[outFor(dir, c)] = media.Info{Video: []media.VideoTrack{{Codec: "hevc", Encoder: "Lavc61.3.100 hevc_qsv"}}}
	m := &failDefaultQSV{Media: base}
	d := NewDetector(m, dir, []Candidate{c}, nil).WithDevices()
	d.runPass(context.Background(), "", "", nil, nil)
	if len(d.cur.Devices) != 1 || d.cur.Devices[0].LowPower {
		t.Fatalf("devices = %+v; want one default-mode record", d.cur.Devices)
	}
	for _, argv := range m.seen {
		if slices.Contains(argv, "-low_power:v:0") {
			t.Errorf("a default-mode card's pass ran a low-power argv: %v", argv)
		}
	}
}
