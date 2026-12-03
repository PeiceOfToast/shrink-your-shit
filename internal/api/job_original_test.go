// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// originalEnv is a ready server with the job routes wired: a signed-in cookie and the env.
func originalEnv(t *testing.T) (*env, *http.Cookie) {
	t.Helper()
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.Jobs(e.queue, e.catalog, e.flows, e.bus, nil)
	return e, cookie
}

// originalJob writes one job row in state and returns its id, so a test can give it a real replace.
func originalJob(t *testing.T, e *env, state string) int64 {
	t.Helper()
	var id int64
	if err := e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO jobs (file_id, library_id, workflow_id, path, state, outcome, queued_at, started_at, finished_at,
			size_before, size_after, queued_by, attempt, tries, top, preview)
			VALUES (1, 1, 1, '/lib/movie.mkv', ?, 'smaller', 1, 1000, 2000, 1000, 400, 'test', 1, 1, 0, 0)`, state)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// swappedJobFor runs a real swap under the job's id and returns the journal row it wrote. keepDays is the swap's own
// settle choice: 0 purges the copy instead of trashing it.
func swappedJobFor(t *testing.T, e *env, jobID int64, keepDays int) int64 {
	t.Helper()
	lib := t.TempDir()
	orig := filepath.Join(lib, "movie.mkv")
	staged := filepath.Join(lib, "out.staged.mkv")
	if err := os.WriteFile(orig, []byte("ORIGINAL-BYTES-0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("NEW-BYTES-ABCDEFGHIJKLMNOP"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := safety.Swap(context.Background(), safety.NewJournal(e.db), safety.SwapPlan{
		JobID: jobID, Original: orig, Staged: staged, Final: orig, KeepDays: keepDays,
	}); err != nil {
		t.Fatalf("swap: %v", err)
	}
	var id int64
	if err := e.db.Read().QueryRow(`SELECT id FROM replace_journal ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// journalUntil is the Original line's until for the job's latest journal row: its time plus the swap's keep-days.
func journalUntil(t *testing.T, e *env, jobID int64, days int) string {
	t.Helper()
	var updated int64
	if err := e.db.Read().QueryRowContext(t.Context(),
		`SELECT updated_at FROM replace_journal WHERE job_id = ? ORDER BY id DESC LIMIT 1`, jobID).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	return utcJSON(time.Unix(updated, 0).Add(time.Duration(days) * 24 * time.Hour))
}

// originalOf reads the job detail's Original line.
func originalOf(t *testing.T, e *env, cookie *http.Cookie, id int64) originalJSON {
	t.Helper()
	rec := e.do(http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d", id), "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("job %d = %d %s", id, rec.Code, rec.Body)
	}
	var body struct {
		Original originalJSON `json:"original"`
	}
	decodeInto(t, rec, &body)
	return body.Original
}

// TestJobDetailSaysWhatHappenedToTheOriginal: page 05's Original line is the replace journal's record, one value per
// outcome, each built through the real swap, sweep and put-back code (live put-back check, observation 1).
func TestJobDetailSaysWhatHappenedToTheOriginal(t *testing.T) {
	t.Run("not_yet: the job has not finished", func(t *testing.T) {
		e, cookie := originalEnv(t)
		got := originalOf(t, e, cookie, originalJob(t, e, "running"))
		if got.Action != "not_yet" || got.Until != nil {
			t.Fatalf("original = %+v; want not_yet with no until", got)
		}
	})

	t.Run("not_touched: a done job that kept its original", func(t *testing.T) {
		e, cookie := originalEnv(t)
		got := originalOf(t, e, cookie, originalJob(t, e, "done"))
		if got.Action != "not_touched" || got.Until != nil {
			t.Fatalf("original = %+v; want not_touched with no until", got)
		}
	})

	t.Run("not_touched: a skipped job kept its original", func(t *testing.T) {
		e, cookie := originalEnv(t)
		got := originalOf(t, e, cookie, originalJob(t, e, "skipped"))
		if got.Action != "not_touched" || got.Until != nil {
			t.Fatalf("original = %+v; want not_touched with no until", got)
		}
	})

	t.Run("trashed: the swap settled and the trash holds the copy", func(t *testing.T) {
		e, cookie := originalEnv(t)
		if err := safety.NewJournal(e.db).SetKeepDays(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
		id := originalJob(t, e, "done")
		swappedJobFor(t, e, id, 7)
		got := originalOf(t, e, cookie, id)
		if got.Action != "trashed" || got.Until == nil {
			t.Fatalf("original = %+v; want trashed with an until", got)
		}
		// until is the trash time plus the same keep-days the sweep uses.
		if want := journalUntil(t, e, id, 3); *got.Until != want {
			t.Fatalf("until = %q; want the three-day keep from the trash time (%q)", *got.Until, want)
		}
	})

	t.Run("trashed: a failed job whose swap settled before it failed", func(t *testing.T) {
		e, cookie := originalEnv(t)
		if err := safety.NewJournal(e.db).SetKeepDays(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
		id := originalJob(t, e, "failed")
		swappedJobFor(t, e, id, 7)
		got := originalOf(t, e, cookie, id)
		if got.Action != "trashed" || got.Until == nil {
			t.Fatalf("original = %+v; want trashed with an until", got)
		}
		if want := journalUntil(t, e, id, 3); *got.Until != want {
			t.Fatalf("until = %q; want %q", *got.Until, want)
		}
	})

	t.Run("trashed: a cancelled job whose swap settled before the cancel", func(t *testing.T) {
		e, cookie := originalEnv(t)
		if err := safety.NewJournal(e.db).SetKeepDays(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
		id := originalJob(t, e, "cancelled")
		swappedJobFor(t, e, id, 7)
		got := originalOf(t, e, cookie, id)
		if got.Action != "trashed" || got.Until == nil {
			t.Fatalf("original = %+v; want trashed with an until", got)
		}
	})

	t.Run("deleted: the sweep purged the copy", func(t *testing.T) {
		e, cookie := originalEnv(t)
		id := originalJob(t, e, "done")
		replacedFixtureFor(t, e, false, id)
		if _, err := safety.SweepTrash(context.Background(), safety.NewJournal(e.db), tomorrowPlusEight(), 7); err != nil {
			t.Fatal(err)
		}
		got := originalOf(t, e, cookie, id)
		if got.Action != "deleted" || got.Until != nil {
			t.Fatalf("original = %+v; want deleted with no until", got)
		}
	})

	t.Run("restored: the put-back returned the original", func(t *testing.T) {
		e, cookie := originalEnv(t)
		id := originalJob(t, e, "done")
		_, _, rowID := replacedFixtureFor(t, e, false, id)
		rec := e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", rowID), "", write(withSession(cookie)), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("restore = %d %s", rec.Code, rec.Body)
		}
		got := originalOf(t, e, cookie, id)
		if got.Action != "restored" || got.Until != nil {
			t.Fatalf("original = %+v; want restored with no until", got)
		}
	})

	t.Run("restored: a failed job whose swap was put back", func(t *testing.T) {
		e, cookie := originalEnv(t)
		id := originalJob(t, e, "failed")
		_, _, rowID := replacedFixtureFor(t, e, false, id)
		rec := e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", rowID), "", write(withSession(cookie)), false)
		if rec.Code != http.StatusOK {
			t.Fatalf("restore = %d %s", rec.Code, rec.Body)
		}
		got := originalOf(t, e, cookie, id)
		if got.Action != "restored" || got.Until != nil {
			t.Fatalf("original = %+v; want restored with no until", got)
		}
	})

	t.Run("trashed: two swaps for one job read the latest", func(t *testing.T) {
		e, cookie := originalEnv(t)
		if err := safety.NewJournal(e.db).SetKeepDays(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
		id := originalJob(t, e, "done")
		first := swappedJobFor(t, e, id, 7)
		swappedJobFor(t, e, id, 7)
		// Age the older row, so a reader taking it would answer a different until than the latest row.
		if err := e.db.Tx(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE replace_journal SET updated_at = updated_at - 86400 WHERE id = ?`, first)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got := originalOf(t, e, cookie, id)
		if got.Action != "trashed" || got.Until == nil {
			t.Fatalf("original = %+v; want trashed with an until", got)
		}
		if want := journalUntil(t, e, id, 3); *got.Until != want {
			t.Fatalf("until = %q; want the latest row's cutoff %q", *got.Until, want)
		}
	})

	t.Run("deleted: a keep-0 swap purged the copy", func(t *testing.T) {
		e, cookie := originalEnv(t)
		id := originalJob(t, e, "done")
		swappedJobFor(t, e, id, 0)
		got := originalOf(t, e, cookie, id)
		if got.Action != "deleted" || got.Until != nil {
			t.Fatalf("original = %+v; want deleted with no until", got)
		}
	})

	// A journal read that fails must not read as "Left where it was": that would tell the person an original is
	// intact when the record could not be read. The page shows its error state instead.
	t.Run("error: a failed journal read answers the error, not not_touched", func(t *testing.T) {
		e, cookie := originalEnv(t)
		id := originalJob(t, e, "done")
		// Drop one column the journal read selects, not the table: the jobs list's own put-back subquery still works,
		// so the request fails at the journal read this line is about.
		if err := e.db.Tx(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE replace_journal DROP COLUMN orig_hash`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		rec := e.do(http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d", id), "", write(withSession(cookie)), false)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("job %d with an unreadable journal = %d %s; want the internal error", id, rec.Code, rec.Body)
		}
		code, _, _ := errorBody(t, rec)
		if code != "internal" {
			t.Fatalf("the answer's code = %q; want internal", code)
		}
	})
}
