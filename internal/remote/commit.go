// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import "time"

// CommitTimeout bounds a staged file's commit on the server: it moves files under a journal, so it must finish or
// fail as a whole, and a share that stopped answering must not hold the finish call for ever. It is the wire's
// bound, so a worker's finish call waits longer than it (review #1003 re-review).
const CommitTimeout = 2 * time.Minute

// UploadCommitTimeout bounds a no-mount commit on the server: it re-runs the whole result check on the uploaded
// file, reading it through and decoding it, so it can take far longer than moving a file on a shared folder.
const UploadCommitTimeout = 30 * time.Minute

// finishWait is how long this machine waits for a finish's answer: the server commits under CommitTimeout before
// it records the result, so the call outlasts that bound with room for the record itself. A no-mount job's commit
// is bounded by UploadCommitTimeout, so its finish waits past that instead.
const (
	finishWait       = CommitTimeout + time.Minute
	uploadFinishWait = UploadCommitTimeout + time.Minute
)
