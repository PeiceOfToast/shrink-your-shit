// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package steps

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// probeInfo is an ordinary 1080p H.264 file with two audio tracks and one subtitle.
func probeInfo(codec string, width, height int) media.Info {
	return media.Info{
		Path:      "/library/Movies/clip.mkv",
		Format:    media.Format{Names: []string{"matroska", "webm"}, Duration: 60_000_000_000},
		Video:     []media.VideoTrack{{Index: 0, Codec: codec, Width: width, Height: height, BitDepth: 8}},
		Audio:     []media.AudioTrack{{Index: 1, Codec: "eac3", Language: "eng"}, {Index: 2, Codec: "aac", Language: "ger"}},
		Subtitles: []media.SubtitleTrack{{Index: 3, Codec: "subrip", Language: "eng"}},
	}
}

func videoSettings(format string, quality int) VideoSettings {
	return VideoSettings{Format: format, Quality: quality, UseGpu: false, IfGpuFails: "cpu",
		BitrateLevel: "medium", Preset: ptr("normal"), HDR: ptr("keep")}
}

// TestVideoCRFTable is page 07's slider table: five positions of three formats, each moved by
// its size row (+1 at 2160p, 0 at 1440p and 1080p, -1 at 720p and sd).
func TestVideoCRFTable(t *testing.T) {
	// The page's processor column at 1080p, position 1 to 5.
	base := map[string][5]int{
		"hevc": {27, 25, 23, 21, 19},
		"h264": {22, 20, 18, 16, 14},
		"av1":  {36, 34, 32, 30, 28},
	}
	shift := map[string]int{"2160": 1, "1440": 0, "1080": 0, "720": -1, "sd": -1}
	for format, numbers := range base {
		for q := 1; q <= 5; q++ {
			for row, s := range shift {
				want := numbers[q-1] + s
				if got := videoCRF(format, q, row); got != want {
					t.Errorf("%s quality %d row %s: crf = %d, want %d", format, q, row, got, want)
				}
			}
		}
	}
}

// TestVideoPlansTheEncode fills the plan's video part and names the processor honestly.
func TestVideoPlansTheEncode(t *testing.T) {
	var p encode.Plan
	d, err := VideoStep{}.Plan(videoSettings("hevc", 3), flow.PlanInput{Info: probeInfo("h264", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || d.Reason != "video.convert" || d.Label != "Converting to HEVC (the file is H.264)" {
		t.Errorf("decision = %+v, want a convert that names the source codec", d)
	}
	if p.Video.Codec != encode.CodecHEVC || p.Video.CRF == nil || *p.Video.CRF != 23 {
		t.Errorf("video plan = %+v, want HEVC at CRF 23", p.Video)
	}
	if p.Video.BitDepth != encode.DepthSource || p.Video.HDR != encode.HDRKeep {
		t.Errorf("bit depth/HDR = %v/%q, want the source's", p.Video.BitDepth, p.Video.HDR)
	}
	if got := d.Detail["row"]; got != "1080" {
		t.Errorf("row = %v, want 1080", got)
	}
}

func TestVideoAlreadyTarget(t *testing.T) {
	var p encode.Plan
	d, err := VideoStep{}.Plan(videoSettings("hevc", 3), flow.PlanInput{Info: probeInfo("hevc", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Work || d.Reason != "video.already_target" || d.Label != "Already HEVC" {
		t.Errorf("decision = %+v, want already HEVC", d)
	}
	if p.Video.Codec != "" {
		t.Errorf("plan video = %+v, want untouched", p.Video)
	}
}

// TestVideoHEVCOverTheSizeTargetConverts: the codec alone is not "nothing to do". A 1080p HEVC file
// under a 720p cap converts, and the label names the target that decided it (user bug 11-29).
func TestVideoHEVCOverTheSizeTargetConverts(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.Size = ptr("720")
	var p encode.Plan
	d, err := VideoStep{}.Plan(set, flow.PlanInput{Info: probeInfo("hevc", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || d.Reason != "video.convert" {
		t.Fatalf("decision = %+v; a 1080p HEVC file under a 720p cap converts", d)
	}
	if d.Label != "Converting to HEVC: the picture is 1080p; the target is 720p" {
		t.Errorf("label = %q; it must name the target that decided it", d.Label)
	}
	if p.Video.Codec != encode.CodecHEVC || p.Video.Scale.Height != 720 {
		t.Errorf("video plan = %+v; want HEVC scaled to 720p", p.Video)
	}
}

// TestVideoCodecChangeAndDownscaleAreBothNamed: a 1080p H.264 file under a 720p HEVC workflow converts for
// two reasons, so the label names both. Before, a codec change hid the downscale (field-test finding 6).
func TestVideoCodecChangeAndDownscaleAreBothNamed(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.Size = ptr("720")
	var p encode.Plan
	d, err := VideoStep{}.Plan(set, flow.PlanInput{Info: probeInfo("h264", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || d.Reason != "video.convert" {
		t.Fatalf("decision = %+v; a 720p cap on a 1080p H.264 file converts", d)
	}
	want := "Converting to HEVC (the file is H.264; the picture is 1080p; the target is 720p)"
	if d.Label != want {
		t.Errorf("label = %q, want %q", d.Label, want)
	}
	if p.Video.Scale.Height != 720 {
		t.Errorf("scale = %+v, want 720p", p.Video.Scale)
	}
}

// TestVideoHEVCWithinTheSizeTargetSkips: at or below the cap the codec match is enough, and the
// label says which target was compared.
func TestVideoHEVCWithinTheSizeTargetSkips(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.Size = ptr("720")
	var p encode.Plan
	d, err := VideoStep{}.Plan(set, flow.PlanInput{Info: probeInfo("hevc", 1280, 720)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Work || d.Reason != "video.already_target" {
		t.Fatalf("decision = %+v; a 720p HEVC file under a 720p cap skips", d)
	}
	if d.Label != "Already HEVC at or below 720p" {
		t.Errorf("label = %q; it must name the targets it compared", d.Label)
	}
	if p.Video.Codec != "" {
		t.Errorf("plan video = %+v, want untouched", p.Video)
	}
}

// TestVideoHEVCIsComparedOnEveryTarget: colour depth, frame rate and HDR are targets too. A file
// already in the codec converts when it is over one and skips when it meets them all.
func TestVideoHEVCIsComparedOnEveryTarget(t *testing.T) {
	// Colour depth: 8-bit under a 10-bit target converts; 10-bit under it skips.
	ten := videoSettings("hevc", 3)
	ten.BitDepth = ptr(10)
	var p encode.Plan
	d, err := VideoStep{}.Plan(ten, flow.PlanInput{Info: probeInfo("hevc", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || p.Video.BitDepth != encode.Depth10 {
		t.Errorf("8-bit HEVC under a 10-bit target = %+v, depth %v; want a convert to 10-bit", d, p.Video.BitDepth)
	}
	if d.Label != "Converting to HEVC: the picture is 8-bit; the target is 10-bit" {
		t.Errorf("label = %q", d.Label)
	}
	deep := probeInfo("hevc", 1920, 1080)
	deep.Video[0].BitDepth = 10
	if d, err = (VideoStep{}).Plan(ten, flow.PlanInput{Info: deep}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Work || d.Reason != "video.already_target" || d.Label != "Already HEVC at or below 10-bit" {
		t.Errorf("10-bit HEVC under a 10-bit target = %+v; want nothing to do", d)
	}

	// Frame rate: 60 fps under a 30 fps target converts, and the plan lowers it.
	slow := videoSettings("hevc", 3)
	slow.FPS = ptr(30.0)
	fast := probeInfo("hevc", 1920, 1080)
	fast.Video[0].FrameRate = media.Rational{Num: 60, Den: 1}
	if d, err = (VideoStep{}).Plan(slow, flow.PlanInput{Info: fast}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || p.Video.FPS != 30 {
		t.Errorf("60 fps under a 30 fps target = %+v, fps %v; want a convert to 30", d, p.Video.FPS)
	}
	if d.Label != "Converting to HEVC: 60 fps is over the 30 fps target" {
		t.Errorf("label = %q", d.Label)
	}

	// HDR: an HDR10 HEVC file under Convert to SDR converts; under Leave HDR files alone it is left
	// alone before the codec is considered.
	hdr := probeInfo("hevc", 1920, 1080)
	hdr.Video[0].ColorTransfer = "smpte2084"
	tonemap := videoSettings("hevc", 3)
	tonemap.HDR = ptr("tonemap")
	if d, err = (VideoStep{}).Plan(tonemap, flow.PlanInput{Info: hdr}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || p.Video.HDR != encode.HDRTonemap {
		t.Errorf("HDR10 HEVC under Convert to SDR = %+v, hdr %v; want a tonemapping convert", d, p.Video.HDR)
	}
	if d.Label != "Converting to HEVC: HDR10 is not the SDR target" {
		t.Errorf("label = %q", d.Label)
	}
	leave := videoSettings("hevc", 3)
	leave.HDR = ptr("skip")
	if d, err = (VideoStep{}).Plan(leave, flow.PlanInput{Info: hdr}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Work || d.Reason != "video.hdr_skipped" || d.Label != "Left alone: HDR10" {
		t.Errorf("HDR10 HEVC under Leave HDR files alone = %+v; want it left alone", d)
	}
}

// TestVideoHEVCIsComparedOnItsBitrateTarget: when the workflow sets a bitrate, a file over it
// converts even at the right codec, resolution and frame rate; one at or below it skips.
func TestVideoHEVCIsComparedOnItsBitrateTarget(t *testing.T) {
	mbps, ok := flow.Ladder().LevelFor("hevc", "720", "medium")
	if !ok {
		t.Fatal("the ladder has no medium HEVC number for 720p")
	}
	set := videoSettings("hevc", 3)
	set.Size = ptr("720")
	set.RateControl = ptr("cbr")

	over := probeInfo("hevc", 1280, 720)
	over.Video[0].BitRate = int64(2 * mbps * 1e6)
	var p encode.Plan
	d, err := VideoStep{}.Plan(set, flow.PlanInput{Info: over}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || p.RateControl == nil || p.RateControl.AvgMbps != mbps {
		t.Errorf("a 720p HEVC file over the bitrate = %+v, rate %+v; want a convert at the ladder's %.2f Mb/s", d, p.RateControl, mbps)
	}
	if !strings.Contains(d.Label, "Mb/s is over the ") || !strings.Contains(d.Label, "Mb/s target") {
		t.Errorf("label = %q; it must name the bitrate that decided it", d.Label)
	}

	under := probeInfo("hevc", 1280, 720)
	under.Video[0].BitRate = int64(mbps / 2 * 1e6)
	if d, err = (VideoStep{}).Plan(set, flow.PlanInput{Info: under}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Work || d.Reason != "video.already_target" {
		t.Errorf("a 720p HEVC file at or below the bitrate = %+v; want nothing to do", d)
	}
	if !strings.Contains(d.Label, "Mb/s") {
		t.Errorf("label = %q; the skipped targets must say the bitrate was compared", d.Label)
	}
}

// TestVideoReadsTheMainStreamNotCoverArt: the decision works on the main picture. A 1080p HEVC file
// whose cover art comes first is still over a 720p cap (the probe check for the same user bug).
func TestVideoReadsTheMainStreamNotCoverArt(t *testing.T) {
	info := probeInfo("hevc", 1920, 1080)
	info.Video = append([]media.VideoTrack{
		{Index: 0, Codec: "png", Width: 600, Height: 600, AttachedPicture: true},
	}, info.Video...)
	set := videoSettings("hevc", 3)
	set.Size = ptr("720")
	var p encode.Plan
	d, err := VideoStep{}.Plan(set, flow.PlanInput{Info: info}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !d.Work || d.Label != "Converting to HEVC: the picture is 1080p; the target is 720p" {
		t.Errorf("decision = %+v; want the main 1080p picture compared, not the cover", d)
	}
}

func TestVideoRowUsesTheUprightPicture(t *testing.T) {
	info := probeInfo("h264", 3840, 2160)
	info.Video[0].Rotation = 90 // upright 2160x3840: the 2160 row, not 1080
	if got := resolutionRow(info.Video[0]); got != "2160" {
		t.Errorf("row = %s, want 2160", got)
	}
	if got := resolutionRow(media.VideoTrack{Width: 640, Height: 480}); got != "sd" {
		t.Errorf("480p row = %s, want sd", got)
	}
}

func TestVideoWithoutAPictureIsAnError(t *testing.T) {
	info := media.Info{Path: "/library/clip.mkv", Audio: probeInfo("h264", 1, 1).Audio}
	var p encode.Plan
	_, err := VideoStep{}.Plan(videoSettings("hevc", 3), flow.PlanInput{Info: info}, &p)
	var pe *flow.PlanError
	if !errors.As(err, &pe) || pe.Code != "video.no_video" {
		t.Errorf("error = %v, want video.no_video", err)
	}
}

func TestVideoValidate(t *testing.T) {
	def := VideoStep{}.Def()
	check := VideoStep{}.Validate(videoSettings("hevc", 3),
		flow.ValidateContext{Env: flow.Env{Encoders: []string{"libx264", "libx265"}}})
	if len(check.Problems) != 0 {
		t.Errorf("problems = %+v, want none", check.Problems)
	}
	if check.Summary != "HEVC · quality 3 · graphics card off" {
		t.Errorf("summary = %q", check.Summary)
	}
	if len(check.Disabled) != 1 || check.Disabled[0].Field != "ifGpuFails" {
		t.Errorf("disabled = %+v, want ifGpuFails greyed when the card is off", check.Disabled)
	}

	// A worker list without the format's encoder greys that choice; the page names the missing name.
	check = VideoStep{}.Validate(videoSettings("av1", 3),
		flow.ValidateContext{Env: flow.Env{Encoders: []string{"libx264", "libx265"}}})
	if len(check.Disabled) == 0 || check.Disabled[0].Field != "format" || check.Disabled[0].Value != "av1" {
		t.Errorf("disabled = %+v, want the av1 choice greyed", check.Disabled)
	}

	// The card on with no card anywhere greys useGpu.
	gpu := videoSettings("hevc", 3)
	gpu.UseGpu = true
	check = VideoStep{}.Validate(gpu, flow.ValidateContext{Env: flow.Env{Encoders: []string{"libx265"}}})
	if len(check.Disabled) != 1 || check.Disabled[0].Field != "useGpu" {
		t.Errorf("disabled = %+v, want useGpu greyed without a card", check.Disabled)
	}

	// An out-of-range value is caught again even when it did not come through DecodeSettings.
	bad := videoSettings("hevc", 9)
	check = VideoStep{}.Validate(bad, flow.ValidateContext{Env: flow.Env{Encoders: []string{"libx265"}}})
	if len(check.Problems) != 1 || check.Problems[0].Code != "setting.range" {
		t.Errorf("problems = %+v, want the range", check.Problems)
	}
	_ = def
}

func TestVideoDefaults(t *testing.T) {
	s, err := flow.DecodeSettings(VideoStep{}.Def(), []byte(`{}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := s.(VideoSettings)
	if got.Format != "hevc" || got.Quality != 3 || !got.UseGpu || got.IfGpuFails != "cpu" {
		t.Errorf("defaults = %+v", got)
	}
}

// TestVideoRefusesBadAdvancedSettingsAtRun is TagProblems on the advanced fields: the same rules
// DecodeSettings applies are checked again at run time, because an old flow may be out of range.
func TestVideoRefusesBadAdvancedSettingsAtRun(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.BitDepth = ptr(9)
	set.AvgMbps = ptr(0.05)
	check := VideoStep{}.Validate(set, flow.ValidateContext{})
	var fields []string
	for _, p := range check.Problems {
		fields = append(fields, p.Field+":"+p.Code)
	}
	for _, want := range []string{"bitDepth:setting.choice", "avgMbps:setting.range"} {
		if !slices.Contains(fields, want) {
			t.Errorf("problems = %v, want %s", fields, want)
		}
	}
}

// ladderPlan is the plan a rate-control setting makes, with the scale the flow would write.
func ladderPlan(t *testing.T, set VideoSettings, info media.Info, scale encode.Scale) encode.RateControl {
	t.Helper()
	p := encode.Plan{Video: encode.VideoPlan{Scale: scale}}
	if _, err := (VideoStep{}).Plan(set, flow.PlanInput{Info: info}, &p); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if p.RateControl == nil {
		t.Fatal("the plan has no rate control")
	}
	if p.Video.CRF != nil {
		t.Errorf("the plan kept CRF %d beside the bitrate", *p.Video.CRF)
	}
	return *p.RateControl
}

func almost(got, want float64) bool {
	d := got - want
	return d < 1e-9 && d > -1e-9
}

// TestVideoTakesTheLadderNumber: with a level, the engine takes the ladder's number for the output
// picture's row and format, raised for 60 fps and HDR files and never above the source's own rate.
func TestVideoTakesTheLadderNumber(t *testing.T) {
	vbr := videoSettings("hevc", 3)
	vbr.RateControl = ptr("vbr")
	vbr.UseGpu = false

	// 1080p, 30 fps, SDR, HEVC, Medium: the ladder's 1080/medium number, and the at-most is 1.5×.
	rate := ladderPlan(t, vbr, probeInfo("h264", 1920, 1080), encode.Scale{})
	if !almost(rate.AvgMbps, 3.6) || !almost(rate.MaxMbps, 5.4) {
		t.Errorf("1080p medium = %v/%v, want 3.6/5.4", rate.AvgMbps, rate.MaxMbps)
	}

	// The format's own column: H.264 at 1080p medium is 6.
	h264 := vbr
	h264.Format = "h264"
	if rate := ladderPlan(t, h264, probeInfo("hevc", 1920, 1080), encode.Scale{}); !almost(rate.AvgMbps, 6) {
		t.Errorf("h264 1080p medium = %v, want 6", rate.AvgMbps)
	}

	// The level picks the column; Low and High are the ladder's own numbers.
	low := vbr
	low.BitrateLevel = "low"
	if rate := ladderPlan(t, low, probeInfo("h264", 1920, 1080), encode.Scale{}); !almost(rate.AvgMbps, 1.8) {
		t.Errorf("1080p low = %v, want 1.8", rate.AvgMbps)
	}
	high := vbr
	high.BitrateLevel = "high"
	if rate := ladderPlan(t, high, probeInfo("h264", 1920, 1080), encode.Scale{}); !almost(rate.AvgMbps, 5.4) {
		t.Errorf("1080p high = %v, want 5.4", rate.AvgMbps)
	}

	// 60 fps raises the number by the ladder's factor.
	fast := probeInfo("h264", 1920, 1080)
	fast.Video[0].FrameRate = media.Rational{Num: 60, Den: 1}
	if rate := ladderPlan(t, vbr, fast, encode.Scale{}); !almost(rate.AvgMbps, 3.6*1.4) {
		t.Errorf("60 fps = %v, want %v", rate.AvgMbps, 3.6*1.4)
	}

	// HDR raises it too, and the two factors multiply.
	hdr := probeInfo("h264", 1920, 1080)
	hdr.Video[0].BitDepth = 10
	hdr.Video[0].ColorTransfer = "smpte2084"
	if rate := ladderPlan(t, vbr, hdr, encode.Scale{}); !almost(rate.AvgMbps, 3.6*1.25) {
		t.Errorf("HDR = %v, want %v", rate.AvgMbps, 3.6*1.25)
	}
	hdr.Video[0].FrameRate = media.Rational{Num: 60, Den: 1}
	if rate := ladderPlan(t, vbr, hdr, encode.Scale{}); !almost(rate.AvgMbps, 3.6*1.4*1.25) {
		t.Errorf("60 fps HDR = %v, want %v", rate.AvgMbps, 3.6*1.4*1.25)
	}
}

// TestVideoUsesTheOutputRowsNumber: a 4K source scaled to 1080 is a 1080 file, so it reads the 1080
// row rather than the 4K one. Without a scale it reads its own row.
func TestVideoUsesTheOutputRowsNumber(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.RateControl = ptr("cbr")
	set.BitrateLevel = "high"
	uhd := probeInfo("h264", 3840, 2160)

	if rate := ladderPlan(t, set, uhd, encode.Scale{}); !almost(rate.AvgMbps, 18) {
		t.Errorf("4K high without a scale = %v, want 18 (the 2160 row)", rate.AvgMbps)
	}
	if rate := ladderPlan(t, set, uhd, encode.Scale{Height: 1080}); !almost(rate.AvgMbps, 5.4) {
		t.Errorf("4K high scaled to 1080 = %v, want 5.4 (the 1080 row)", rate.AvgMbps)
	}
	// A rotated 4K phone clip is upright 2160x3840; the scale box fits its upright height.
	portrait := probeInfo("h264", 3840, 2160)
	portrait.Video[0].Rotation = 90
	if rate := ladderPlan(t, set, portrait, encode.Scale{Height: 1080}); !almost(rate.AvgMbps, 5.4) {
		t.Errorf("rotated 4K scaled to 1080 = %v, want 5.4", rate.AvgMbps)
	}
}

// TestVideoNeverAsksForMoreThanTheSource: the ladder's number is a ceiling under the source's own
// rate, because spending more than the original would gain nothing.
func TestVideoNeverAsksForMoreThanTheSource(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.RateControl = ptr("vbr")
	set.BitrateLevel = "high"
	info := probeInfo("h264", 1920, 1080)
	info.Video[0].BitRate = 2_000_000 // 2 Mb/s

	// A same-size output stays under the source's rate by the 10 % margin: 2 Mb/s source, so 1.8.
	rate := ladderPlan(t, set, info, encode.Scale{})
	if !almost(rate.AvgMbps, 1.8) || !almost(rate.MaxMbps, 1.8) {
		t.Errorf("capped = %v/%v, want 1.8/1.8 (the source's rate less the margin)", rate.AvgMbps, rate.MaxMbps)
	}

	// A container that does not name the stream's rate gives the file's overall rate less its audio: the overall rate
	// carries the audio, so the picture's share is what is left, then the 10 % margin.
	info.Video[0].BitRate = 0
	info.Format.BitRate = 3_000_000
	for i := range info.Audio {
		info.Audio[i].BitRate = 256_000
	}
	want := (3 - 0.256*float64(len(info.Audio))) * 0.9
	if rate := ladderPlan(t, set, info, encode.Scale{}); !almost(rate.AvgMbps, want) {
		t.Errorf("format rate cap = %v, want %v (the overall rate less each audio track, less the margin)", rate.AvgMbps, want)
	}
}

// TestVideoCustomUsesTheTypedNumbers: Custom takes the person's average and at-most as typed, with
// no ladder lookup and no source cap; CBR uses only the average.
func TestVideoCustomUsesTheTypedNumbers(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.RateControl = ptr("vbr")
	set.BitrateLevel = "custom"
	set.AvgMbps = ptr(4.2)
	set.MaxMbps = ptr(7.5)
	info := probeInfo("h264", 1920, 1080)
	info.Video[0].BitRate = 2_000_000 // a typed number is not capped by the source

	rate := ladderPlan(t, set, info, encode.Scale{})
	if !almost(rate.AvgMbps, 4.2) || !almost(rate.MaxMbps, 7.5) {
		t.Errorf("custom vbr = %v/%v, want 4.2/7.5", rate.AvgMbps, rate.MaxMbps)
	}

	// A custom VBR with no typed at-most takes the ladder's factor.
	set.MaxMbps = nil
	if rate := ladderPlan(t, set, info, encode.Scale{}); !almost(rate.MaxMbps, 4.2*1.5) {
		t.Errorf("custom vbr without an at-most = %v, want %v", rate.MaxMbps, 4.2*1.5)
	}

	// Custom CBR uses the average alone; the at-most is the same rate.
	cbr := set
	cbr.RateControl = ptr("cbr")
	cbr.MaxMbps = ptr(9.0)
	if rate := ladderPlan(t, cbr, info, encode.Scale{}); !almost(rate.AvgMbps, 4.2) || rate.MaxMbps != 0 {
		t.Errorf("custom cbr = %v/%v, want 4.2 with no separate at-most", rate.AvgMbps, rate.MaxMbps)
	}
}

// TestVideoCustomWithoutAnAverageIsAnError: there is no number to encode at, and guessing one would
// ignore what the person asked for.
func TestVideoCustomWithoutAnAverageIsAnError(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.RateControl = ptr("cbr")
	set.BitrateLevel = "custom"
	var p encode.Plan
	_, err := VideoStep{}.Plan(set, flow.PlanInput{Info: probeInfo("h264", 1920, 1080)}, &p)
	var pe *flow.PlanError
	if !errors.As(err, &pe) || pe.Code != "video.no_bitrate" {
		t.Errorf("error = %v, want video.no_bitrate", err)
	}
}

// TestVideoGreysVBRForAFormatWithoutIt: AV1 has no variable bitrate, so the check greys that choice
// of an AV1 flow with the page's sentence.
func TestVideoGreysVBRForAFormatWithoutIt(t *testing.T) {
	set := videoSettings("av1", 3)
	set.RateControl = ptr("vbr")
	check := VideoStep{}.Validate(set, flow.ValidateContext{})
	want := "Variable bitrate doesn't work with AV1 yet. Pick Constant bitrate or Quality, or another format."
	found := false
	for _, d := range check.Disabled {
		if d.Field == "rateControl" && d.Value == "vbr" && d.Why == want {
			found = true
		}
	}
	if !found {
		t.Errorf("disabled = %+v, want rateControl/vbr greyed with %q", check.Disabled, want)
	}

	// HEVC and H.264 do take it, so nothing is greyed for either.
	for _, format := range []string{"hevc", "h264"} {
		ok := videoSettings(format, 3)
		ok.RateControl = ptr("vbr")
		for _, d := range (VideoStep{}).Validate(ok, flow.ValidateContext{}).Disabled {
			if d.Field == "rateControl" {
				t.Errorf("%s: disabled = %+v, want VBR offered", format, d)
			}
		}
	}
}

// TestVideoAdvancedIsBuilt pins that every advanced setting is acted on now: none of them is a
// problem, two passes included (they were "not yet" until the encoder made both passes).
func TestVideoAdvancedIsBuilt(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.Size = ptr("1080")
	set.Preset = ptr("slower")
	set.FPS = ptr(30.0)
	set.BitDepth = ptr(10)
	set.HDR = ptr("tonemap")
	set.KeepDolbyVision = true
	set.RateControl = ptr("vbr")
	set.BitrateLevel = "high"
	set.AvgMbps = ptr(3.6)
	set.TwoPass = true
	check := VideoStep{}.Validate(set, flow.ValidateContext{})
	if len(check.Problems) != 0 {
		t.Errorf("problems = %+v, want none: every advanced setting is built", check.Problems)
	}
	// A bitrate greys the slider, and the summary says which bitrate instead of the quality.
	disabled := false
	for _, d := range check.Disabled {
		if d.Field == "quality" && strings.Contains(d.Why, "bitrate") {
			disabled = true
		}
	}
	if !disabled {
		t.Errorf("disabled = %+v, want the Quality slider greyed", check.Disabled)
	}
	// The card's line states the bitrate's rule, not the quality: a recommended level reads from each file.
	if want := "HEVC · variable bitrate, set by each file's resolution"; check.Summary != want || strings.Contains(check.Summary, "quality") {
		t.Errorf("summary = %q, want %q", check.Summary, want)
	}

	// The defaults are the engine's current behaviour: nothing to report.
	def, err := flow.DecodeSettings(VideoStep{}.Def(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if problems := (VideoStep{}).Validate(def, flow.ValidateContext{}).Problems; len(problems) != 0 {
		t.Errorf("defaults problems = %+v, want none", problems)
	}
}

// TestVideoSummaryNamesTheBitrate: the closed card names a number only where the person typed one — Custom's
// average, variable or constant — and every recommended (ladder) level states the rule instead, because the
// plan takes each file's number from its own resolution. A picture size does not change that: an HDR or 48 fps+
// source is raised above the row's number (#947). The words are the editor's mock's.
func TestVideoSummaryNamesTheBitrate(t *testing.T) {
	named := videoSettings("hevc", 3)
	named.RateControl = ptr("vbr")
	named.BitrateLevel = "high"
	named.Size = ptr("1080")
	namedCbr := named
	namedCbr.RateControl = ptr("cbr")
	namedCbr.BitrateLevel = "low"
	noSize := named
	noSize.BitrateLevel = "medium"
	noSize.Size = nil
	noSizeCbr := noSize
	noSizeCbr.RateControl = ptr("cbr")
	box := noSize
	box.Size = ptr("custom")
	box.Width = ptr(1920)
	box.Height = ptr(1080)
	custom := named
	custom.BitrateLevel = "custom"
	custom.AvgMbps = ptr(3.6)
	customCbr := custom
	customCbr.RateControl = ptr("cbr")
	customSize := custom
	customSize.Size = ptr("2160")
	untyped := custom
	untyped.AvgMbps = nil
	cases := []struct {
		name     string
		set      VideoSettings
		want     string
		noNumber bool
	}{
		{"a recommended level states the rule, even with a size set", named, "HEVC · variable bitrate, set by each file's resolution", true},
		{"a recommended level, constant", namedCbr, "HEVC · constant bitrate, set by each file's resolution", true},
		{"a recommended level with the size left alone", noSize, "HEVC · variable bitrate, set by each file's resolution", true},
		{"a recommended level, constant, size left alone", noSizeCbr, "HEVC · constant bitrate, set by each file's resolution", true},
		{"a recommended level in a Custom box", box, "HEVC · variable bitrate, set by each file's resolution", true},
		{"Custom's typed average", custom, "HEVC · variable bitrate about 3.6 Mb/s", false},
		{"Custom's typed average, constant", customCbr, "HEVC · constant bitrate about 3.6 Mb/s", false},
		{"Custom names its average whatever the size", customSize, "HEVC · variable bitrate about 3.6 Mb/s", false},
		{"Custom without an average has no number", untyped, "HEVC · variable bitrate", true},
		{"quality, no bitrate", videoSettings("hevc", 3), "HEVC · quality 3 · graphics card off", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := (VideoStep{}).Validate(c.set, flow.ValidateContext{}).Summary
			if got != c.want {
				t.Errorf("summary = %q, want %q", got, c.want)
			}
			// A card that states the rule must not also read like a single number for every file.
			if c.noNumber && (strings.Contains(got, "Mb/s") || strings.ContainsAny(got, "0123456789")) {
				t.Errorf("summary = %q, want no number", got)
			}
		})
	}
}

// TestVideoDolbyVisionNeedsHEVC is page 07's greyed check box with its sentence.
func TestVideoDolbyVisionNeedsHEVC(t *testing.T) {
	set := videoSettings("h264", 3)
	set.KeepDolbyVision = true
	check := VideoStep{}.Validate(set, flow.ValidateContext{})
	found := false
	for _, d := range check.Disabled {
		if d.Field == "keepDolbyVision" && d.Why == "Only with HEVC." {
			found = true
		}
	}
	if !found {
		t.Errorf("disabled = %+v, want the Dolby Vision greyed on H.264", check.Disabled)
	}
}

// The plan line names the codecs being swapped and nothing else: which encoder runs is decided when the encode starts,
// and the job log says it then, so the plan never claims a card the file will not use. The source's codec is the value
// that decided the conversion, so it belongs in the sentence (the user's reference log: the decision and why).
func TestVideoLabelNamesTheSourceCodecNotTheCard(t *testing.T) {
	var p encode.Plan
	s := videoSettings("hevc", 3)
	s.UseGpu = true
	d, err := VideoStep{}.Plan(s, flow.PlanInput{Info: probeInfo("h264", 1920, 1080)}, &p)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if d.Label != "Converting to HEVC (the file is H.264)" {
		t.Errorf("label = %q, want both codecs", d.Label)
	}
	for _, enc := range []string{"x265", "qsv", "nvenc", "vaapi", "processor", "card"} {
		if strings.Contains(strings.ToLower(d.Label), strings.ToLower(enc)) {
			t.Errorf("label = %q; the encoder is not decided yet, so it must not be named", d.Label)
		}
	}
}

// TestVideoTwoPassesReachThePlan: the box is a variable-bitrate choice. Under VBR it reaches the plan the encoder
// builds; a stored one under constant bitrate is the hidden box it is, and the file encodes in one pass.
func TestVideoTwoPassesReachThePlan(t *testing.T) {
	set := videoSettings("hevc", 3)
	set.UseGpu = false
	set.RateControl = ptr("vbr")
	set.TwoPass = true
	if rate := ladderPlan(t, set, probeInfo("h264", 1920, 1080), encode.Scale{}); !rate.TwoPass {
		t.Errorf("VBR with two passes: plan = %+v, want TwoPass", rate)
	}
	set.RateControl = ptr("cbr")
	if rate := ladderPlan(t, set, probeInfo("h264", 1920, 1080), encode.Scale{}); rate.TwoPass {
		t.Errorf("CBR: plan = %+v, want one pass", rate)
	}
	set.RateControl = ptr("vbr")
	set.TwoPass = false
	if rate := ladderPlan(t, set, probeInfo("h264", 1920, 1080), encode.Scale{}); rate.TwoPass {
		t.Errorf("box off: plan = %+v, want one pass", rate)
	}
}
