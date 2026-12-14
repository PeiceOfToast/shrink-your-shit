// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package encode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// twoPassPlan is basePlan with a variable bitrate in two passes and a pass log.
func twoPassPlan(codec Codec, log string) Plan {
	plan := basePlan(codec)
	plan.Video.CRF = nil
	plan.RateControl = &RateControl{Mode: "vbr", AvgMbps: 5, MaxMbps: 7, TwoPass: true}
	plan.PassLog = log
	return plan
}

// flagOf is the value after a flag, or "" when the flag is not there.
func flagOf(argv []string, flag string) string {
	v, _ := flagValue(argv, flag)
	return v
}

func TestBuildTwoPassesX264(t *testing.T) {
	res := buildOK(t, twoPassPlan(CodecH264, "/stage/twopass"), baseInfo(), cpuRung(CodecH264))
	first, second := res.FirstPass, res.Argv
	if first == nil {
		t.Fatal("no first pass")
	}
	if got := flagOf(first, "-pass:v:0"); got != "1" {
		t.Errorf("first pass -pass = %q, want 1: %v", got, first)
	}
	if got := flagOf(second, "-pass:v:0"); got != "2" {
		t.Errorf("second pass -pass = %q, want 2: %v", got, second)
	}
	for name, argv := range map[string][]string{"first": first, "second": second} {
		if got := flagOf(argv, "-passlogfile:v:0"); got != "/stage/twopass" {
			t.Errorf("%s pass log = %q", name, got)
		}
		// The log is named outright: ffmpeg would number it by the output's place, which an
		// extracted subtitle moves in the second pass only.
		if got := flagOf(argv, "-x264-params:v:0"); got != "stats=/stage/twopass.log" {
			t.Errorf("%s pass x264 params = %q", name, got)
		}
		if got := flagOf(argv, "-b:v:0"); got != "5000k" {
			t.Errorf("%s pass bitrate = %q, want 5000k", name, got)
		}
	}
	// The measuring pass maps the video only and writes nothing.
	if n := strings.Count(strings.Join(first, " "), "-map "); n != 1 {
		t.Errorf("first pass maps %d streams, want the video only: %v", n, first)
	}
	if tail := first[len(first)-3:]; !slices.Equal(tail, []string{"-f", "null", "-"}) {
		t.Errorf("first pass ends %v, want the null output", tail)
	}
	if slices.Contains(first, "-c:a") || slices.Contains(first, "out.mkv") {
		t.Errorf("first pass has the audio or the output: %v", first)
	}
	if second[len(second)-1] != "out.mkv" || !slices.Contains(second, "-c:a") {
		t.Errorf("second pass is not the whole file: %v", second)
	}
}

func TestBuildTwoPassesX265SharesItsParams(t *testing.T) {
	plan := twoPassPlan(CodecHEVC, `C:\Media\.syp-stage-7\twopass`)
	plan.RateControl.Mode = "cbr"
	plan.RateControl.MaxMbps = 0
	res := buildOK(t, plan, baseInfo(), cpuRung(CodecHEVC))
	if slices.Contains(res.FirstPass, "-pass:v:0") || slices.Contains(res.Argv, "-pass:v:0") {
		t.Error("libx265 ignores -pass; the passes must go through -x265-params")
	}
	// Strict CBR shares the one -x265-params flag; the Windows path's ':' and '\' are escaped.
	stats := `stats=C\:\\Media\\.syp-stage-7\\twopass.stats`
	if got := flagOf(res.FirstPass, "-x265-params:v:0"); got != "hrd=1:strict-cbr=1:pass=1:"+stats {
		t.Errorf("first pass x265 params = %q", got)
	}
	if got := flagOf(res.Argv, "-x265-params:v:0"); got != "hrd=1:strict-cbr=1:pass=2:"+stats {
		t.Errorf("second pass x265 params = %q", got)
	}
	if n := strings.Count(strings.Join(res.Argv, " "), "-x265-params"); n != 1 {
		t.Errorf("%d -x265-params flags, want 1", n)
	}
}

func TestBuildTwoPassesOnCards(t *testing.T) {
	nv := buildOK(t, twoPassPlan(CodecHEVC, ""), baseInfo(), cardRung(FamilyNVENC, CodecHEVC, ""))
	if nv.FirstPass != nil {
		t.Errorf("NVENC makes its passes in one run, got a first pass: %v", nv.FirstPass)
	}
	// -2pass: the fast and medium presets would override -multipass with one pass.
	if got := flagOf(nv.Argv, "-2pass:v:0"); got != "1" {
		t.Errorf("NVENC -2pass = %q, want 1", got)
	}
	for _, family := range []Family{FamilyQSV, FamilyVAAPI} {
		res := buildOK(t, twoPassPlan(CodecHEVC, ""), baseInfo(), cardRung(family, CodecHEVC, "/dev/dri/renderD128"))
		if res.FirstPass != nil || slices.Contains(res.Argv, "-2pass:v:0") || slices.Contains(res.Argv, "-pass:v:0") {
			t.Errorf("%s: a card with no second pass still got one: %v", family, res.Argv)
		}
		if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "one pass") }) {
			t.Errorf("%s: notes %q do not say the file was encoded in one pass", family, res.Notes)
		}
	}
}

func TestBuildTwoPassesNeedALog(t *testing.T) {
	if _, err := Build(twoPassPlan(CodecH264, ""), baseInfo(), cpuRung(CodecH264)); !errors.Is(err, ErrInvalidPlan) {
		t.Errorf("error = %v, want ErrInvalidPlan for two passes without a pass log", err)
	}
	// One pass needs none.
	plan := twoPassPlan(CodecH264, "")
	plan.RateControl.TwoPass = false
	if res := buildOK(t, plan, baseInfo(), cpuRung(CodecH264)); res.FirstPass != nil || slices.Contains(res.Argv, "-pass:v:0") {
		t.Errorf("one pass got pass flags: %v", res.Argv)
	}
}

// TestRealTwoPasses runs both passes for real, on each processor encoder, with a pass log in a folder whose name has
// the characters -x265-params splits and escapes on, and a subtitle extracted beside the file (an output before
// the new file in the second pass only). Both write the file at a bitrate near the average.
func TestRealTwoPasses(t *testing.T) {
	requireRealTools(t)
	encoders := listedEncoders(t)
	for _, codec := range []Codec{CodecH264, CodecHEVC} {
		t.Run(string(codec), func(t *testing.T) {
			name, _ := CPUEncoder(codec)
			if !encoders[name] {
				if os.Getenv("SYP_REQUIRE_FFMPEG") != "" {
					t.Fatalf("this ffmpeg build has no %s and SYP_REQUIRE_FFMPEG is set", name)
				}
				t.Skipf("this ffmpeg build has no %s", name)
			}
			dir := t.TempDir()
			srt := filepath.Join(dir, "in.srt")
			if err := os.WriteFile(srt, []byte("1\n00:00:00,500 --> 00:00:02,000\nHello\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			src := makeVideoSource(t, dir, "src.mkv",
				"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=4", "-i", srt,
				"-map", "0", "-map", "1", "-c:s", "srt",
				"-c:v", "libx264", "-preset", "ultrafast", "-crf", "10", "-pix_fmt", "yuv420p")
			info, err := media.Probe(context.Background(), src)
			if err != nil {
				t.Fatalf("probe: %v", err)
			}
			stage := filepath.Join(dir, "stage'1")
			if err := os.Mkdir(stage, 0o755); err != nil {
				t.Fatal(err)
			}
			plan := Plan{
				Video:       VideoPlan{Codec: codec, Preset: "faster"},
				RateControl: &RateControl{Mode: "vbr", AvgMbps: 0.4, MaxMbps: 0.8, TwoPass: true},
				Container:   ContainerMKV,
				Output:      filepath.Join(dir, "out.mkv"),
				PassLog:     filepath.Join(stage, "twopass"),
				SidecarDir:  stage,
				Subtitles:   []StreamPlan{{Index: 1, Action: StreamExtract, Part: "eng"}},
			}
			res, err := Build(plan, info, cpuRung(codec))
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			for k, argv := range [][]string{res.FirstPass, res.Argv} {
				run, err := media.Run(context.Background(), append([]string{"ffmpeg"}, argv...), nil)
				if err != nil {
					t.Fatalf("pass %d: %v\n%s", k+1, err, strings.Join(run.KeyLines, "\n"))
				}
				if k == 0 {
					// The measuring pass wrote its statistics, and no file.
					logs, _ := filepath.Glob(filepath.Join(stage, "twopass*"))
					if len(logs) == 0 {
						t.Fatal("the first pass wrote no statistics")
					}
					if _, err := os.Stat(plan.Output); err == nil {
						t.Fatal("the first pass wrote the output")
					}
				}
			}
			if _, err := os.Stat(StagedSidecar(stage, 0)); err != nil {
				t.Errorf("the extracted subtitle: %v", err)
			}
			st, err := os.Stat(plan.Output)
			if err != nil {
				t.Fatal(err)
			}
			kbps := float64(st.Size()) * 8 / 4 / 1000
			if kbps < 200 || kbps > 600 {
				t.Errorf("%s two passes: %.0f kb/s, want near the 400 kb/s average", name, kbps)
			}
		})
	}
}
