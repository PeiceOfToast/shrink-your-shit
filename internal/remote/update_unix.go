// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

//go:build unix

package remote

import (
	"os"
	"syscall"
)

// reexecSelf replaces this process with exe, with the same arguments and environment. It returns only on failure.
func reexecSelf(exe string, argv []string) error {
	return syscall.Exec(exe, argv, os.Environ())
}
