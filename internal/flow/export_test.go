// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package flow

import "time"

// SetUploadedEncoderProbeTimeoutForTest sets the encoder lookup's timeout and returns the one it replaced.
func SetUploadedEncoderProbeTimeoutForTest(d time.Duration) (old time.Duration) {
	old = uploadedEncoderProbeTimeout
	uploadedEncoderProbeTimeout = d
	return old
}
