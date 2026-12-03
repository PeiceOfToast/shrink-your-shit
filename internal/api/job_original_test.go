// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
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

	t.Run("trashed: the swap settled and the trash holds the copy", func(t *testing.T) {
		e, cookie := originalEnv(t)
		journal := safety.NewJournal(e.db)
		if err := journal.SetKeepDays(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
		id := originalJob(t, e, "done")
		replacedFixtureFor(t, e, false, id)
		got := originalOf(t, e, cookie, id)
		if got.Action != "trashed" || got.Until == nil {
			t.Fatalf("original = %+v; want trashed with an until", got)
		}
		// until is the trash time plus the same keep-days the sweep uses.
		var updated int64
		if err := e.db.Read().QueryRowContext(t.Context(),
			`SELECT updated_at FROM replace_journal WHERE job_id = ? ORDER BY id DESC LIMIT 1`, id).Scan(&updated); err != nil {
			t.Fatal(err)
		}
		want := utcJSON(time.Unix(updated, 0).Add(3 * 24 * time.Hour))
		if *got.Until != want {
			t.Fatalf("until = %q; want the three-day keep from the trash time (%q)", *got.Until, want)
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
}
