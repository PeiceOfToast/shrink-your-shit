// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"errors"
	"testing"
)

// TestSharePauseStopsClaimsUntilResumed: a library whose share dropped is skipped beside the
// person's own pause — no claim takes its jobs, an enqueue for it is refused — and clearing the
// share pause (reconnect) lets both happen again without the person touching anything (S3-7 §4).
func TestSharePauseStopsClaimsUntilResumed(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	waiting := env.enqueue(t, 1, 1)

	// The share drops: the library waits for it, but the person did not pause it.
	env.exec(t, `UPDATE libraries SET share_paused = 1, share_down_at = 1800000000000 WHERE id = 1`)

	if job, err := env.q.Claim(ctx, "w", ClaimOptions{}); err != nil || job != nil {
		t.Fatalf("claim on a share-paused library took %v (err %v), want nothing", job, err)
	}
	if _, _, err := env.q.Enqueue(ctx, 2, 1, 1, 1, "/m/b.mkv", "test"); !errors.Is(err, ErrLibraryUnavailable) {
		t.Fatalf("enqueue on a share-paused library: err = %v, want ErrLibraryUnavailable", err)
	}
	if n := env.countJobs(t); n != 1 {
		t.Fatalf("%d jobs, want only the waiting one", n)
	}

	// The share answers again: the pause is cleared and the waiting job may be taken.
	env.exec(t, `UPDATE libraries SET share_paused = 0, share_down_at = NULL WHERE id = 1`)
	job, err := env.q.Claim(ctx, "w", ClaimOptions{})
	if err != nil || job == nil || job.ID != waiting {
		t.Fatalf("claim after the resume = %v (err %v), want job %d", job, err, waiting)
	}
}

// TestSharePauseLeavesOtherLibrariesAlone: the pause is per library. One library waiting for its
// share does not hold back another library's jobs, and a claim with neither library named still
// takes the one that is ready.
func TestSharePauseLeavesOtherLibrariesAlone(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	env.addLibrary(t, 2, false)
	shareLib := env.enqueue(t, 1, 1)
	readyLib := env.enqueue(t, 2, 2)
	env.exec(t, `UPDATE libraries SET share_paused = 1 WHERE id = 1`)

	job, err := env.q.Claim(ctx, "w", ClaimOptions{})
	if err != nil || job == nil || job.ID != readyLib {
		t.Fatalf("claim = %v (err %v), want the ready library's job %d", job, err, readyLib)
	}
	if job.ID == shareLib {
		t.Fatal("a share-paused library's job was claimed")
	}
}
