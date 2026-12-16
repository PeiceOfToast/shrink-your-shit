// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import (
	"os"
	"time"
)

// SetUploadedEncoderProbeTimeoutForTest sets the encoder lookup's timeout and returns the one it replaced.
func SetUploadedEncoderProbeTimeoutForTest(d time.Duration) (old time.Duration) {
	old = uploadedEncoderProbeTimeout
	uploadedEncoderProbeTimeout = d
	return old
}

// RefuseChownForTest makes giving a new file the original's owner or group fail, as a system that does not allow it
// would, and returns the function that restores it.
func RefuseChownForTest() (restore func()) {
	old := chown
	chown = func(string, int, int) error { return os.ErrPermission }
	return func() { chown = old }
}
