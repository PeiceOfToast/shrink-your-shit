// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"os"
	"syscall"
	"testing"
)

// TestShareDownTreatsADropErrnoAsDown: a network file system that lost its server answers ENOTCONN,
// ESTALE or EIO, which is the share gone rather than a permission problem.
func TestShareDownTreatsADropErrnoAsDown(t *testing.T) {
	saved := statMountPoint
	t.Cleanup(func() { statMountPoint = saved })
	for _, errno := range []syscall.Errno{syscall.ENOTCONN, syscall.ESTALE, syscall.EIO} {
		e := errno
		statMountPoint = func(string) (os.FileInfo, error) {
			return nil, &os.PathError{Op: "lstat", Path: "/mnt/share", Err: e}
		}
		if !ShareDown("/mnt/share") {
			t.Errorf("%v was not taken as the share dropping", errno)
		}
	}
}
