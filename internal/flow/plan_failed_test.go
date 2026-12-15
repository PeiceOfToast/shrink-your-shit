// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// clipAt is a 12 s 640x360 H.264 clip with AAC audio at the given path, the kind two test-machine files were.
func clipAt(path string) media.Info {
	return media.Info{
		Path:   path,
		Format: media.Format{Names: []string{"matroska", "webm"}, Duration: 12 * time.Second, Size: 1_000_000, BitRate: 700_000},
		Video:  []media.VideoTrack{{Codec: "h264", Profile: "High", Width: 640, Height: 360, FrameRate: media.Rational{Num: 25, Den: 1}, PixelFormat: "yuv420p", BitDepth: 8}},
		Audio:  []media.AudioTrack{{Codec: "aac", Channels: 2, SampleRate: 48000, Language: "eng"}},
	}
}

// A guided flow that saves next to the original with no suffix used to plan nothing: every .mkv was refused. The guide
// writes the starter's suffix now, so the flow plans the file and queues it.
func TestGuidedNextToOriginalPlansAMkvSource(t *testing.T) {
	a := flow.MergeAnswers(flow.Answers{"original": "next_to_original", "fileType": "mkv"}, flow.DefaultAnswers())
	f, problems := flow.FromAnswers(a, flow.DefaultAnswers())
	if len(problems) > 0 {
		t.Fatalf("problems %+v", problems)
	}
	queue, reason, err := flow.DecideFileErr(flow.Revision{WorkflowID: 7, Rev: 1, Flow: f}, clipAt("/lib/clip.mkv"))
	if err != nil || !queue {
		t.Fatalf("decide = (%v, %q, %v); want queued", queue, reason, err)
	}
}

// A flow that cannot plan a file says why: the error is the planner's text, and the reason code stays plan_failed.
func TestDecideFileErrCarriesThePlannerText(t *testing.T) {
	rev := flow.Revision{WorkflowID: 7, Rev: 1, Flow: nextToOriginalNoSuffix(t)}
	queue, reason, err := flow.DecideFileErr(rev, clipAt("/lib/clip.mkv"))
	if queue || reason != "plan_failed" {
		t.Fatalf("decide = (%v, %q); want left alone as plan_failed", queue, reason)
	}
	if err == nil || !strings.Contains(err.Error(), "add a suffix") {
		t.Fatalf("error = %v; want the planner's text about the suffix", err)
	}
	if q, r := flow.DecideFile(rev, clipAt("/lib/clip.mkv")); q || r != "plan_failed" {
		t.Errorf("DecideFile = (%v, %q); want the same plan_failed as before", q, r)
	}
}

// nextToOriginalNoSuffix is the starter flow saved next to the original with the suffix cleared: the flow a guided
// workflow used to save, which every .mkv source is refused under.
func nextToOriginalNoSuffix(t *testing.T) flow.Flow {
	t.Helper()
	f := starterFlow(t)
	for i, ref := range f.Steps {
		if ref.Type != "file.save" {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(ref.Settings, &s); err != nil {
			t.Fatal(err)
		}
		s["where"] = "next_to"
		s["nameSuffix"] = ""
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		f.Steps[i].Settings = b
	}
	return f
}
