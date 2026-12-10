// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

//go:build !unix

package remote

import "errors"

// reexecSelf cannot replace a running process here, so the update is left to the person.
func reexecSelf(exe string, argv []string) error {
	return errors.New("Update this worker by hand.")
}
