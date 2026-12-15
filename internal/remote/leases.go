// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// A lease is how a paired machine holds the job it is running (page 10; remote workers PR 3). The
// claim writes it, every renew extends it, and a job whose lease runs out goes back to the queue. A
// worker that stops talking leaves its jobs to the sweep, not to the server's start-up recovery.

// LeaseFor is how long a claim holds a job without a renew. The worker renews every RenewEvery, so a
// lease that lapsed means the worker missed several calls.
const LeaseFor = 60 * time.Second

// RenewEvery is how often a worker extends its lease while it runs the job.
const RenewEvery = 10 * time.Second

// LeaseIDLen is a lease id's length in hex digits: 12 bytes, the 24-hex name the worker's and the
// server's lease folders carry (L-REM-3).
const LeaseIDLen = 24

// IsLeaseID says whether s is one of NewLeaseID's: 24 lowercase hex digits and nothing else. A lease id names
// folders on both sides, so anything else must never reach a path.
func IsLeaseID(s string) bool {
	if len(s) != LeaseIDLen {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// NewLeaseID is a lease's id: 24 random hex digits. It names the lease folders a run may leave on
// both sides, so it is also what those folders are found by when the lease ends.
func NewLeaseID() string {
	b := make([]byte, LeaseIDLen/2)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("remote: no random lease id: %v", err))
	}
	return hex.EncodeToString(b)
}
