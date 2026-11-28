// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"errors"
	"syscall"
)

// isDropError is the errno half of the share predicate: a network file system that lost its server
// answers ENOTCONN, ESTALE or EIO, which is the share gone rather than a permission problem. Other
// OSes have no such errnos to read here, and there the mount table decides.
func isDropError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.ENOTCONN || errno == syscall.ESTALE || errno == syscall.EIO
}
