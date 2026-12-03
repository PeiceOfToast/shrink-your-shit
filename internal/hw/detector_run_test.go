// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"reflect"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media/fake"
)

// A test another computer asked for is a normal pass with callbacks: each verdict is heard as its test ends, the
// finished pass is heard once, and Current serves what it found, so the next heartbeat's report is the test's.
func TestRunTestTellsEachVerdictAndTheFinishedPass(t *testing.T) {
	dir := t.TempDir()
	c := Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc", Device: "/dev/dri/renderD128"}
	m := &fake.Media{
		Runs:   []fake.RunScript{{}},
		Probes: map[string]media.Info{outFor(dir, c): {Video: []media.VideoTrack{{Codec: "hevc", Encoder: "Lavc61.3.100 hevc_qsv"}}}},
	}
	d := NewDetector(m, dir, []Candidate{c}, nil)
	var told []Verdict
	done := make(chan Answer, 1)
	if !d.RunTest("7", func(v Verdict) {
		told = append(told, v)
	}, func(a Answer) { done <- a }) {
		t.Fatal("RunTest = false; want the pass started")
	}
	select {
	case a := <-done:
		if len(told) != 1 || told[0].Encoder != "hevc_qsv" || !told[0].Available {
			t.Fatalf("the verdicts told = %+v; want hevc_qsv passed", told)
		}
		if len(a.Inventory.Verdicts) != 1 || !a.Inventory.Verdicts[0].Available {
			t.Fatalf("the finished pass = %+v; want the one verdict", a.Inventory)
		}
		cur, ok := d.Current()
		if !ok || !reflect.DeepEqual(cur.Inventory.Verdicts, a.Inventory.Verdicts) {
			t.Fatalf("Current = %+v, %v; want the pass the caller was given", cur.Inventory, ok)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the pass never finished")
	}
}
