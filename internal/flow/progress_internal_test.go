// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// TestProgressLineSaysHowFarAndHowFast: the line carries the values the reference log asks for — the
// percent done and the frame rate — not just the time and the size.
func TestProgressLineSaysHowFarAndHowFast(t *testing.T) {
	for _, tc := range []struct {
		name  string
		p     media.Progress
		total time.Duration
		want  string
	}{
		{"two fifths of a four-minute file",
			media.Progress{OutTime: 100 * time.Second, TotalSize: 1200000000, FPS: 30.0, Speed: 3.1},
			4 * time.Minute, "Encoded 42% (0:01:40), 1.2 GB, 30.0 fps, 3.1x"},
		{"no source length",
			media.Progress{OutTime: 100 * time.Second, Speed: 3.1}, 0, "Encoded 0:01:40, 3.1x"},
		{"past the source's end",
			media.Progress{OutTime: 90 * time.Second}, time.Minute, "Encoded 100% (0:01:30)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := progressLine(tc.p, tc.total); got != tc.want {
				t.Errorf("progressLine = %q, want %q", got, tc.want)
			}
		})
	}
}
