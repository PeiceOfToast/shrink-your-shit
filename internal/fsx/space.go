// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package fsx

import (
	"fmt"
	"strconv"
)

// LowSpaceDefault is page 11's processing.lowSpaceGB when nothing is saved: below it on a disk, new jobs wait.
const LowSpaceDefault = 10

// Low says whether free bytes are below limitGB whole gigabytes.
func Low(free uint64, limitGB int) bool {
	return free < uint64(limitGB)<<30
}

// GB formats a byte count the way the health check and the low-space gate name it.
func GB(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%d GB", b>>30)
	}
	return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
}

// The two places a short disk can be, in the words both the health check and the gate's log line use, so the page and
// the log can never name the same disk two ways.
const (
	OnDataDisk    = "on the data disk"
	OnLibraryDisk = "on the library's disk"
)

// WaitSentence is the sentence for a disk that is short: where it is, how much is free, and what new jobs do. The
// health check and the gate's log line both use it, so the page and the log say the same thing.
func WaitSentence(where string, free uint64, limitGB int) string {
	return "Only " + GB(free) + " free " + where + "; new jobs wait until there is " + strconv.Itoa(limitGB) + " GB."
}

// WaitReason is the short line the Jobs list puts on a waiting job: "Waiting: only 8 GB free on the library's
// disk." It names the disk with the same words as WaitSentence; the limit and the advice stay on the Health page.
func WaitReason(where string, free uint64) string {
	return "Waiting: only " + GB(free) + " free " + where + "."
}
