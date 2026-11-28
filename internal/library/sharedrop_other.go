// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

//go:build !linux

package library

// isDropError has no errnos to read on an OS without the Linux network file systems' ones; there the
// share predicate rests on the mount table alone.
func isDropError(error) bool { return false }
