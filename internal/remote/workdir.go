// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"os"
	"path/filepath"

	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
)

// A paired machine's work folder holds what a no-mount job needs while it runs: the download and the staging the
// flow engine makes (proposal §2 PR 4, §3 "No mount"). Each run works in a folder named for its lease, so a run
// that died leaves a folder a start can find, and nothing of an earlier run is ever read.

// SweepWork removes the lease folders an earlier process left. Only a folder named like a lease is ours: the work
// folder may be one a person chose and also keeps other things, so anything else stays.

// DefaultMinFree is the room the work folder must have before this machine asks for a job: enough for a download
// and its staging, so a nearly full disk does not take work it cannot hold (L-REM-8).
const DefaultMinFree = 2 << 30 // 2 GiB

// DefaultWorkDir is where a no-mount job's files wait while it runs: the user's cache folder where the system names
// one, and the temporary folder otherwise.
func DefaultWorkDir() string {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "syp", "work")
	}
	return filepath.Join(os.TempDir(), "syp-work")
}

// SweepWork removes the lease folders an earlier process left in the work folder: their runs ended, so what they
// hold is only taking up room (L-REM-3/4).
func SweepWork(root string) error {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		if !e.IsDir() || !IsLeaseID(e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// freeBytes reads the free space of the volume that holds the work folder. A test sets it.
var freeBytes = fsx.FreeBytes

// workDir is the work folder in use: the client's own, or the default.
func (c *Client) workDir() string {
	if c.WorkDir != "" {
		return c.WorkDir
	}
	return DefaultWorkDir()
}

// roomForWork asks the work folder for room before this machine takes a job, and answers the room it has. A
// folder that cannot be measured takes work: the default folder is made at start, and a job that then cannot be
// downloaded says so in its own words. A folder with less than DefaultMinFree is left alone, so the disk has room
// again before a job is taken.
func (c *Client) roomForWork() (free uint64, ok bool, err error) {
	free, err = freeBytes(c.workDir())
	if err != nil {
		return 0, true, err
	}
	return free, free >= DefaultMinFree, nil
}
