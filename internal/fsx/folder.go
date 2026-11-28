// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package fsx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FolderProbeTimeout bounds one look at a library's folder inside a share's mount. EvalSymlinks and
// Stat on a dead mount can hang for minutes, so every folder check runs in a goroutine the caller
// stops waiting for (risk 2, the #912 lesson). The abandoned goroutine holds no lock and touches
// nothing but the file system.
const FolderProbeTimeout = 5 * time.Second

// folderReal and folderStat are the file system calls the check makes; their own variables so a test
// can hold the check, as statMountPoint does for ShareDown.
var (
	folderReal = filepath.EvalSymlinks
	folderStat = os.Stat
)

// FolderInside reports whether path is a real folder inside the mount at point, reached without a
// link or "..". path may be the point itself. The share's server controls what is in it: a link there
// (an NFS absolute link resolves on this computer) would aim the library, and replace's moves and
// writes, at a local folder. A link anywhere in the chain is refused even when it points back inside
// the mount, so the stored path means what it says.
func FolderInside(point, path string) bool {
	if point == "" || path == "" {
		return false
	}
	point = filepath.Clean(point)
	clean := filepath.Clean(path)
	lexical, err := filepath.Rel(point, clean)
	if err != nil || filepath.IsAbs(lexical) {
		return false
	}
	if lexical == ".." || strings.HasPrefix(lexical, ".."+string(filepath.Separator)) {
		return false
	}
	base, err := folderReal(point)
	if err != nil {
		return false
	}
	real, err := folderReal(clean)
	if err != nil {
		return false
	}
	if rel, err := filepath.Rel(base, real); err != nil || rel != lexical {
		return false
	}
	fi, err := folderStat(real)
	return err == nil && fi.IsDir()
}

// FolderInsideWithin is FolderInside in a bounded goroutine: it answers within the timeout, and a
// folder that has not answered by then is refused, which is what a mount that hangs is. within <= 0
// means FolderProbeTimeout.
func FolderInsideWithin(ctx context.Context, point, path string, within time.Duration) bool {
	if within <= 0 {
		within = FolderProbeTimeout
	}
	done := make(chan bool, 1)
	go func() { done <- FolderInside(point, path) }()
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case ok := <-done:
		return ok
	case <-ctx.Done():
		return false
	case <-t.C:
		return false
	}
}
