// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// twoPassFlow is the starter with its video step at a variable bitrate in two passes, on the processor.
func twoPassFlow(t *testing.T) flow.Flow {
	t.Helper()
	f := starterFlow(t)
	settings, err := json.Marshal(map[string]any{
		"format": "hevc", "quality": 3, "useGpu": false, "ifGpuFails": "cpu",
		"rateControl": "vbr", "twoPass": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Steps[0].Settings = settings
	return f
}

// passLogOf is the statistics file an x265 pass names in its -x265-params, with x265's escapes undone (a Windows
// path is written C\:\\...).
func passLogOf(t *testing.T, argv []string) string {
	t.Helper()
	i := slices.Index(argv, "-x265-params:v:0")
	if i < 0 || i+1 >= len(argv) {
		t.Fatalf("no x265 params: %v", argv)
	}
	_, escaped, ok := strings.Cut(argv[i+1], "stats=")
	if !ok {
		t.Fatalf("no stats file in %q", argv[i+1])
	}
	var b strings.Builder
	for k := 0; k < len(escaped); k++ {
		if escaped[k] == '\\' && k+1 < len(escaped) {
			k++
		}
		b.WriteByte(escaped[k])
	}
	return b.String()
}

// A two-pass run measures first and writes second; the bar runs once across both passes, each pass is named, and the
// statistics are gone when the file is placed.
func TestRunTwoPassesMeasureThenWrite(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	bus := &recorder{}
	var runs [][]string
	var stats string
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			runs = append(runs, argv)
			stats = passLogOf(t, argv)
			if len(runs) == 1 {
				// The measuring pass writes its statistics, as x265 does.
				for _, name := range []string{stats, stats + ".cutree"} {
					if err := os.WriteFile(name, []byte("stats"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			p(media.Progress{OutTime: 30 * time.Second, Speed: 2})
			return media.Result{}, nil
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(context.Background(), runInput(t, root, src), newEnv(m, sf, bus, twoPassFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller {
		t.Fatalf("result = %+v, want smaller", res)
	}
	if len(runs) != 2 {
		t.Fatalf("ffmpeg ran %d times, want 2", len(runs))
	}
	first, second := strings.Join(runs[0], " "), strings.Join(runs[1], " ")
	if !strings.Contains(first, "pass=1:") || !strings.HasSuffix(first, "-f null -") {
		t.Errorf("first run is not the measuring pass: %s", first)
	}
	if !strings.Contains(second, "pass=2:") || runs[1][len(runs[1])-1] != sf.staged[0].Path {
		t.Errorf("second run does not write the staged file: %s", second)
	}
	if filepath.Dir(stats) != sf.staged[0].Folder {
		t.Errorf("statistics at %s, want in the job's staging folder %s", stats, sf.staged[0].Folder)
	}
	for _, name := range []string{stats, stats + ".cutree"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the encode", name)
		}
	}

	var frames []*events.Progress
	notes := map[string]bool{}
	for _, e := range bus.all() {
		if e.Kind == events.KindProgress && e.Progress != nil {
			frames = append(frames, e.Progress)
		}
		if e.Kind == events.KindNote {
			notes[e.Message] = true
		}
	}
	// 30 s of a 60 s source in each pass: a quarter of the way in pass 1, three quarters in pass 2.
	if len(frames) != 2 || frames[0].Pct != 25 || frames[1].Pct != 75 {
		t.Fatalf("progress = %+v, want 25 %% then 75 %%", frames)
	}
	if frames[0].Pass != 1 || frames[0].Passes != 2 || frames[1].Pass != 2 || frames[1].Passes != 2 {
		t.Errorf("passes = %d/%d then %d/%d, want 1/2 then 2/2",
			frames[0].Pass, frames[0].Passes, frames[1].Pass, frames[1].Passes)
	}
	// Pass 1's time left counts the whole second pass too: 30 s + 60 s at 2x.
	if frames[0].ETAms != 45000 || frames[1].ETAms != 15000 {
		t.Errorf("etaMs = %d then %d, want 45000 then 15000", frames[0].ETAms, frames[1].ETAms)
	}
	for _, want := range []string{"Pass 1 of 2: Encoded 50% (0:00:30), 2x", "Pass 2 of 2: Encoded 50% (0:00:30), 2x"} {
		if !notes[want] {
			t.Errorf("log has no %q", want)
		}
	}
}

// A stop during the measuring pass ends the run there: no second pass, and the staging folder with the statistics in
// it is removed.
func TestRunCancelDuringTheFirstPassCleansUp(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	ctx, cancel := context.WithCancel(context.Background())
	runs := 0
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			runs++
			if err := os.WriteFile(passLogOf(t, argv), []byte("stats"), 0o600); err != nil {
				t.Fatal(err)
			}
			cancel()
			<-ctx.Done()
			return media.Result{ExitCode: -1}, ctx.Err()
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	res := flow.Run(ctx, runInput(t, root, src), newEnv(m, sf, &recorder{}, twoPassFlow(t), nil))
	if res.Outcome != flow.OutcomeCancelled {
		t.Fatalf("result = %+v, want cancelled", res)
	}
	if runs != 1 {
		t.Errorf("ffmpeg ran %d times, want only the first pass", runs)
	}
	if _, err := os.Stat(sf.staged[0].Folder); !os.IsNotExist(err) {
		t.Errorf("staging folder %s still there after a cancel in the first pass", sf.staged[0].Folder)
	}
}

// A paired machine's stage-only run hands its staging folder to the server: the statistics are removed from it, so
// the folder carries only the new file.
func TestStageOnlyTwoPassesLeaveNoStatistics(t *testing.T) {
	root, src, info := libraryFile(t, "clip.mkv", "h264")
	var stats string
	m := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return info, nil },
		RunFunc: func(ctx context.Context, argv []string, p func(media.Progress)) (media.Result, error) {
			stats = passLogOf(t, argv)
			if out := argv[len(argv)-1]; out != "-" {
				if err := os.WriteFile(out, []byte("new file"), 0o600); err != nil {
					t.Fatal(err)
				}
				return media.Result{}, nil
			}
			for _, name := range []string{stats, stats + ".cutree"} {
				if err := os.WriteFile(name, []byte("stats"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return media.Result{}, nil
		},
	}
	sf := &fakeSafety{verify: safety.Verdict{OK: true}}
	in := runInput(t, root, src)
	in.StageOnly = true
	res := flow.Run(context.Background(), in, newEnv(m, sf, &recorder{}, twoPassFlow(t), nil))
	if res.Outcome != flow.OutcomeSmaller || res.Staged == nil {
		t.Fatalf("result = %q (%s: %s), want smaller with a staged file", res.Outcome, res.Reason, res.Message)
	}
	entries, err := os.ReadDir(res.Staged.Folder)
	if err != nil {
		t.Fatalf("the staging folder handed to the server: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "twopass") {
			t.Errorf("the staging folder handed to the server still has %s", e.Name())
		}
	}
	if stats == "" || filepath.Dir(stats) != res.Staged.Folder {
		t.Errorf("statistics at %q, want in the staging folder", stats)
	}
}
