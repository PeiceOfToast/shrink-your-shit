// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import "github.com/PeiceOfToast/shrink-your-shit/internal/media"

// DecideFile is the library's decision for one probed file under a published revision: queue it, or the reason it stays
// where it is. The scanner, the queue that a new workflow starts and the library preview all ask this, so they agree.
func DecideFile(rev Revision, info media.Info) (bool, string) {
	queue, reason, _ := DecideFileErr(rev, info)
	return queue, reason
}

// DecideFileErr is DecideFile, and when the file fails to plan, the planner's error too: the reason code stays
// plan_failed for the pages, and the error text says why, for the log.
func DecideFileErr(rev Revision, info media.Info) (bool, string, error) {
	decisions, _, err := PlanFile(rev, info, Env{})
	if err != nil {
		return false, "plan_failed", err
	}
	if !decisions.Work() {
		return false, "nothing_to_do", nil
	}
	return true, "", nil
}
