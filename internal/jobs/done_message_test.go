// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// TestDoneEventSaysWhatHappened: the line a person reads is a sentence with the sizes, in the words
// the Summary uses, not the stored outcome code ("smaller"/"bigger_kept"). The code stays the
// event's reason, where retry decisions and the page's buttons read it.
func TestDoneEventSaysWhatHappened(t *testing.T) {
	const keptReason = "The result did not decode cleanly, so the original was kept."
	cases := []struct {
		name     string
		r        Result
		warnings int
		want     string
	}{
		{"smaller, bytes", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400}, 0,
			"60% smaller · 600 B freed"},
		{"smaller, MB", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000}, 0,
			"73% smaller · 7.3 MB freed"},
		{"smaller, GB", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000_000, SizeAfter: 4_000_000_000}, 0,
			"60% smaller · 6.0 GB freed"},
		{"a bigger file is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, SizeAfter: 10_800_000}, 0,
			"8% bigger · original kept"},
		{"a bigger file replaced anyway", Result{Verdict: VerdictDone, Outcome: "bigger_replaced", SizeBefore: 10_000_000, SizeAfter: 10_800_000}, 0,
			"8% bigger · replaced anyway"},
		{"the same size is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, SizeAfter: 10_000_000}, 0,
			"Same size · original kept"},
		{"one byte bigger on a big file is kept", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000_000, SizeAfter: 10_000_000_001}, 0,
			"Less than 1% bigger · original kept"},
		{"kept by a check, with its reason", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, Reason: keptReason}, 0,
			"Original kept · " + keptReason},
		{"one warning", Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000}, 1,
			"73% smaller · 7.3 MB freed · 1 warning"},
		{"two warnings", Result{Verdict: VerdictDone, Outcome: "bigger_kept", SizeBefore: 10_000_000, Reason: keptReason}, 2,
			"Original kept · " + keptReason + " · 2 warnings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := doneEventFor(t, c.r, c.warnings, true)
			if e.Message != c.want {
				t.Errorf("message = %q; want %q", e.Message, c.want)
			}
			if e.Reason != c.r.Outcome {
				t.Errorf("reason = %q; the outcome code must stay on the event", e.Reason)
			}
		})
	}
}

// TestDoneEventSaysBesideLeftOriginalInPlace: a smaller result saved next to the original (no replace-journal row)
// freed nothing, so its line says the original is left in place instead of a freed size.
func TestDoneEventSaysBesideLeftOriginalInPlace(t *testing.T) {
	r := Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 10_000_000, SizeAfter: 2_700_000}
	if got := doneEventFor(t, r, 1, false).Message; got != "73% smaller · original left in place · 1 warning" {
		t.Errorf("message = %q; want the original left in place, not freed", got)
	}
	bigger := Result{Verdict: VerdictDone, Outcome: "bigger_replaced", SizeBefore: 10_000_000, SizeAfter: 10_800_000}
	if got := doneEventFor(t, bigger, 0, false).Message; got != "8% bigger · original left in place" {
		t.Errorf("message = %q; want the original left in place, not replaced", got)
	}
}

// addJournalRow gives job id a replace-journal row in state, written during its current run (at its started_at): done
// or purged is a swap that replaced the original.
func addJournalRow(t *testing.T, db *store.DB, id int64, state string) {
	t.Helper()
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO replace_journal (job_id, original, trash, staged, final, state,
			orig_file_id, orig_size, orig_mtime, orig_ctime, orig_hash, new_file_id, new_size, new_mtime, new_hash,
			created_at, updated_at)
			SELECT id, '/lib/x.mkv', '/lib/.syp-trash/x.mkv', '/lib/x.part', '/lib/x.mkv', ?,
			'1:1', 1, 1, 1, 'h1', '2:2', 1, 1, 'h2', started_at / 1000, started_at / 1000 FROM jobs WHERE id = ?`, state, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// doneEventFor runs a job to done with r, after warnings warning lines, and returns its done event. replaced gives
// the job a done replace-journal row first, as a Replace save writes before the job ends.
func doneEventFor(t *testing.T, r Result, warnings int, replaced bool) events.Event {
	t.Helper()
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	job := mustClaim(t, env, id)
	if replaced {
		addJournalRow(t, env.db, id, "done")
	}
	ch, stop := env.bus.Subscribe(events.Filter{Kind: events.KindDone, JobID: id})
	defer stop()
	for i := 0; i < warnings; i++ {
		if err := env.bus.Emit(events.Event{JobID: id, Attempt: job.Attempt, Kind: events.KindWarning,
			Level: events.LevelWarn, Message: "a warning line"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.q.Finish(ctx, id, job.Attempt, r); err != nil {
		t.Fatalf("finish: %v", err)
	}
	select {
	case e := <-ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no done event")
		return events.Event{}
	}
}

// TestTallyCountsOnlyReplacedSavings: the library's Saved figure sums only jobs that replaced their original. A
// smaller result saved next to the original (no journal row) and one whose swap was put back freed nothing.
func TestTallyCountsOnlyReplacedSavings(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	finish := func(file int64, journal string) {
		t.Helper()
		id := env.enqueue(t, file, 1)
		job := mustClaim(t, env, id)
		if journal != "" {
			addJournalRow(t, env.db, id, journal)
		}
		if err := env.q.Finish(ctx, id, job.Attempt, Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400}); err != nil {
			t.Fatalf("finish: %v", err)
		}
	}
	finish(1, "done")        // replaced: 600 freed
	finish(2, "purged")      // replaced, original swept: 600 freed
	finish(3, "")            // next to the original: nothing freed
	finish(4, "rolled_back") // put back: nothing freed
	tally, err := env.q.Tally(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tally.Done != 4 || tally.SavedBytes != 1200 || tally.BeforeBytes != 2000 {
		t.Errorf("tally = done %d, saved %d of %d; want 4 done, 1200 saved of 2000 (the two replaced jobs only)",
			tally.Done, tally.SavedBytes, tally.BeforeBytes)
	}
}

// TestRunAgainBesideAfterReplaceFreesNothing: Run again reuses the jobs row. A job whose first run replaced its
// original, run again with a next-to save, still has the first run's done journal row as its latest; that row is from
// an earlier run, so the second run's saving is not freed, and its line says the original is left in place.
func TestRunAgainBesideAfterReplaceFreesNothing(t *testing.T) {
	ctx := context.Background()
	env := newEnv(t)
	env.addLibrary(t, 1, false)
	id := env.enqueue(t, 1, 1)
	job := mustClaim(t, env, id)
	addJournalRow(t, env.db, id, "done")
	if err := env.q.Finish(ctx, id, job.Attempt, Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 1000, SizeAfter: 400}); err != nil {
		t.Fatal(err)
	}
	if tally, err := env.q.Tally(ctx, 1); err != nil || tally.SavedBytes != 600 {
		t.Fatalf("first run: tally saved %d (%v); want 600, the replace freed it", tally.SavedBytes, err)
	}
	if err := env.q.RunAgain(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	env.clk.advance(2 * time.Second) // the second run starts after the first run's journal row was written
	job = mustClaim(t, env, id)
	r := Result{Verdict: VerdictDone, Outcome: "smaller", SizeBefore: 400, SizeAfter: 300}
	if err := env.q.Finish(ctx, id, job.Attempt, r); err != nil {
		t.Fatal(err)
	}
	tally, err := env.q.Tally(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tally.SavedBytes != 0 || tally.BeforeBytes != 0 {
		t.Errorf("tally saved %d of %d; want 0 of 0 (the second run saved next to the original)", tally.SavedBytes, tally.BeforeBytes)
	}
	j, err := env.q.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if j.Replaced || !env.q.leftInPlace(ctx, id, r) {
		t.Errorf("job.Replaced = %v, leftInPlace = %v; want false and true", j.Replaced, env.q.leftInPlace(ctx, id, r))
	}
}
