// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package main

import (
	"fmt"
	"strconv"
	"sync"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// unplannedLog says, in the Log, why the workflow left a file alone. A scan asks about every file on every pass, so
// the same refusal is written once per file and sentence, not once per scan. A file that plans again is forgotten, so
// a later refusal is written again.
type unplannedLog struct {
	mu   sync.Mutex
	said map[string]string // library and path -> the sentence last written for it
}

// eventEmitter is the part of the event bus the log writes to.
type eventEmitter interface {
	Emit(events.Event) error
}

// observe is called with each file's planning result: nil when the workflow can plan it, the planner's error when it
// cannot.
func (u *unplannedLog) observe(bus eventEmitter, libraryID int64, relPath string, planErr error) {
	key := strconv.FormatInt(libraryID, 10) + "\x00" + relPath
	u.mu.Lock()
	if planErr == nil {
		delete(u.said, key)
		u.mu.Unlock()
		return
	}
	if u.said == nil {
		u.said = map[string]string{}
	}
	msg := planErr.Error()
	if u.said[key] == msg {
		u.mu.Unlock()
		return
	}
	u.said[key] = msg
	u.mu.Unlock()
	_ = bus.Emit(events.Event{
		Source: "library", Level: events.LevelWarn, Kind: events.KindWarning,
		Message:   fmt.Sprintf("Left %s alone: the workflow could not plan it: %s", relPath, msg),
		LibraryID: strconv.FormatInt(libraryID, 10),
	})
}
