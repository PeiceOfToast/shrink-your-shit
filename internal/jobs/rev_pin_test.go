// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"testing"
)

// jobRev reads the revision the job row is pinned to; NULL is reported as not valid.
func jobRev(t *testing.T, env *testEnv, id int64) sql.NullInt64 {
	t.Helper()
	var r sql.NullInt64
	if err := env.db.Read().QueryRow(`SELECT workflow_rev FROM jobs WHERE id = ?`, id).Scan(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRetryPinsTheRevisionItIsGiven: a manual retry takes the revision the caller read as published when the person
// pressed Retry (here 2), not the one the job was queued with (3).
func TestRetryPinsTheRevisionItIsGiven(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	env.addFile(t, 1, 1, 1000)
	id, _, err := env.q.Enqueue(ctx, 1, 1, 1, 3, "/media/1.mkv", "test")
	if err != nil {
		t.Fatal(err)
	}
	job := mustClaim(t, env, id)
	if err := env.q.Finish(ctx, id, job.Attempt, Result{Verdict: VerdictFail, Reason: "bad input", FailedStep: "encode"}); err != nil {
		t.Fatal(err)
	}
	if err := env.q.Retry(ctx, id, 2); err != nil {
		t.Fatal(err)
	}
	if r := jobRev(t, env, id); !r.Valid || r.Int64 != 2 {
		t.Fatalf("after a retry the job is pinned to %v; want revision 2, the published one given", r)
	}
}

// TestRunAgainPinsTheRevisionItIsGiven: run again is a new decision by the person, so the job takes the revision the
// caller read as published when they pressed it, not the one it ran before.
func TestRunAgainPinsTheRevisionItIsGiven(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	env.addFile(t, 1, 1, 1000)
	id, _, err := env.q.Enqueue(ctx, 1, 1, 1, 3, "/media/1.mkv", "test")
	if err != nil {
		t.Fatal(err)
	}
	job := mustClaim(t, env, id)
	if err := env.q.Finish(ctx, id, job.Attempt, Result{Verdict: VerdictDone, Outcome: "smaller", Reason: "converted", OutputPath: "/media/out.mkv", SizeBefore: 10, SizeAfter: 5}); err != nil {
		t.Fatal(err)
	}
	if err := env.q.RunAgain(ctx, id, 5); err != nil {
		t.Fatal(err)
	}
	if r := jobRev(t, env, id); !r.Valid || r.Int64 != 5 {
		t.Fatalf("after run again the job is pinned to %v; want the published revision 5, not the old 3", r)
	}
}
