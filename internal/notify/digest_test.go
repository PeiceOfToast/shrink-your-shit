// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// TestSummaryDue is the summary's table: when each mode has to speak. Daily and weekly are due from
// their time on, and the window moves on even with nothing finished; drained needs an empty queue and
// something finished.
func TestSummaryDue(t *testing.T) {
	mon := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) // a Monday
	if mon.Weekday() != time.Monday {
		t.Fatalf("%v is not a Monday", mon)
	}
	lastMonday := mon.AddDate(0, 0, -7)
	sunday := mon.AddDate(0, 0, -1)
	tuesday := mon.AddDate(0, 0, 1)
	at := func(day time.Time, hh, mm int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, time.UTC)
	}
	drained := Summary{Mode: "drained", At: "09:00"}
	daily := Summary{Mode: "daily", At: "07:30"}
	weekly := Summary{Mode: "weekly", At: "07:30"}
	for _, c := range []struct {
		name     string
		sum      Summary
		now      time.Time
		last     time.Time
		empty    bool
		finished int
		want     bool
	}{
		{"off", Summary{Mode: "off", At: "09:00"}, at(mon, 10, 0), at(lastMonday, 10, 0), true, 3, false},
		{"drained while busy", drained, at(mon, 10, 0), at(lastMonday, 10, 0), false, 3, false},
		{"drained with nothing finished", drained, at(mon, 10, 0), at(lastMonday, 10, 0), true, 0, false},
		{"drained with finished work", drained, at(mon, 10, 0), at(lastMonday, 10, 0), true, 2, true},
		{"daily before its time", daily, at(mon, 7, 0), at(sunday, 8, 0), true, 0, false},
		{"daily at its time", daily, at(mon, 7, 30), at(sunday, 8, 0), true, 0, true},
		{"daily after sending", daily, at(mon, 9, 0), at(mon, 7, 31), true, 0, false},
		{"daily with nothing finished", daily, at(mon, 8, 0), at(sunday, 8, 0), true, 0, true},
		{"weekly on Monday at its time", weekly, at(mon, 7, 30), at(lastMonday, 7, 31), true, 0, true},
		{"weekly on Tuesday", weekly, at(tuesday, 7, 30), at(lastMonday, 7, 31), true, 0, false},
	} {
		if got := summaryDue(c.sum, c.now, c.last, c.empty, c.finished); got != c.want {
			t.Errorf("%s: due = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSummaryText is L-NOT-49: the batch line, one decimal of GB as 1e9 bytes, and a batch that came out
// net bigger (a replace-anyway result) says GB bigger.
func TestSummaryText(t *testing.T) {
	got := summaryMessage(digestCounts{converted: 4, saved: 2_500_000_000, waiting: 1, failed: 2}, testNow, nil).Text
	if want := "4 converted, 2.5 GB smaller, 1 waiting to be freed, 2 failed."; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	got = summaryMessage(digestCounts{converted: 2, saved: -500_000_000}, testNow, nil).Text
	if want := "2 converted, 0.5 GB bigger, 0 waiting to be freed, 0 failed."; got != want {
		t.Errorf("a grown batch = %q, want %q", got, want)
	}
}

// TestDigestSummaryCountsTheBatch: two done jobs (one smaller by 1.5 GB, one bigger_kept) and one failed,
// with the smaller one's original still in the trash. The line counts both done jobs as the Dashboard
// counts converted, the smaller one's saved bytes only, the trash copy, and the failure. A copy trashed
// by a job that ended before the window is not in this batch's line.
func TestDigestSummaryCountsTheBatch(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	defer srv.Close()
	create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok3n", Events: []string{"batch.done"}})
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "drained", At: "09:00"}, nil, false); err != nil {
		t.Fatalf("save the summary setting: %v", err)
	}
	clock := testNow
	d := &Digest{Store: s, DB: db,
		Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
		Now:    func() time.Time { return clock }}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	smaller := addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(time.Minute))
	addEndedJob(t, db, jobs.Done, "bigger_kept", 1_000_000_000, 1_200_000_000, clock.Add(2*time.Minute))
	addEndedJob(t, db, jobs.Failed, "", 0, 0, clock.Add(3*time.Minute))
	trashOriginal(t, db, smaller, filepath.Join(t.TempDir(), "x.mkv"))
	// A copy trashed by a job that ended before this window is not in this batch's line.
	earlier := addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(-time.Hour))
	trashOriginal(t, db, earlier, filepath.Join(t.TempDir(), "earlier.mkv"))
	clock = clock.Add(4 * time.Minute)
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	got := target.requests()
	if len(got) != 1 {
		t.Fatalf("%d messages, want exactly one summary", len(got))
	}
	if want := "2 converted, 1.5 GB smaller, 1 waiting to be freed, 1 failed."; got[0].body.Message != want {
		t.Errorf("message = %q, want %q", got[0].body.Message, want)
	}
}

// TestDigestSendsOneSummaryWhenTheQueueDrains: drained mode, a target subscribed to the summary, and a
// job that finishes after the first tick: exactly one batch.done, starting with the converted
// count and linked to the Jobs page, and a second tick sends nothing.
func TestDigestSendsOneSummaryWhenTheQueueDrains(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	defer srv.Close()
	create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok3n", Events: []string{"batch.done"}})
	link := "http://nas:8484"
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "drained", At: "09:00"}, &link, true); err != nil {
		t.Fatalf("save the summary setting: %v", err)
	}
	clock := testNow
	d := &Digest{Store: s, DB: db,
		Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
		Now:    func() time.Time { return clock }}
	// Work that ended before the first tick is not news: the window starts with the summary.
	addFinishedJob(t, db, jobs.Done, testNow.Add(-time.Hour))
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	if got := target.requests(); len(got) != 0 {
		t.Fatalf("the first tick sent %d messages, want none", len(got))
	}
	clock = testNow.Add(time.Minute)
	addFinishedJob(t, db, jobs.Done, clock)
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick with finished work: %v", err)
	}
	got := target.requests()
	if len(got) != 1 {
		t.Fatalf("%d messages, want exactly one summary", len(got))
	}
	if got[0].body.Event != "batch.done" {
		t.Errorf("event = %q, want batch.done", got[0].body.Event)
	}
	if !strings.HasPrefix(got[0].body.Message, "1 converted, ") {
		t.Errorf("message = %q; want it to start %q", got[0].body.Message, "1 converted, ")
	}
	if got[0].body.Link != "http://nas:8484/jobs" {
		t.Errorf("link = %q, want the Jobs page", got[0].body.Link)
	}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if got := target.requests(); len(got) != 1 {
		t.Errorf("a second tick sent again: %d messages", len(got))
	}
}

// TestDigestMovesAnEmptyDayOnWithoutAMessage: a daily summary whose day has nothing finished sends no
// message, and the window still moves to that day so it does not try again until tomorrow.
func TestDigestMovesAnEmptyDayOnWithoutAMessage(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	defer srv.Close()
	create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok3n", Events: []string{"batch.done"}})
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "daily", At: "07:30"}, nil, false); err != nil {
		t.Fatalf("save the summary setting: %v", err)
	}
	clock := testNow
	d := &Digest{Store: s, DB: db,
		Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
		Now:    func() time.Time { return clock }}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	clock = testNow.AddDate(0, 0, 1) // the next day, after 07:30
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick on an empty day: %v", err)
	}
	if got := target.requests(); len(got) != 0 {
		t.Fatalf("an empty day sent %d messages, want none", len(got))
	}
	if state := settings.Get(ctx, db, summarySentKey, digestState{}); !state.LastSent.Equal(clock) {
		t.Errorf("window end = %v, want %v so the day moved on", state.LastSent, clock)
	}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("a second tick the same day: %v", err)
	}
	if got := target.requests(); len(got) != 0 {
		t.Errorf("the same day sent again: %d messages", len(got))
	}
}

// TestDigestTurningItOnStartsAFreshWindow: a job that finishes while the summary is off is not news when
// it is turned back on; only work finished after that goes in the next message.
func TestDigestTurningItOnStartsAFreshWindow(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	defer srv.Close()
	create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok3n", Events: []string{"batch.done"}})
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "off", At: "09:00"}, nil, false); err != nil {
		t.Fatalf("save the summary setting: %v", err)
	}
	clock := testNow
	d := &Digest{Store: s, DB: db,
		Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
		Now:    func() time.Time { return clock }}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	// Work finished while it was off.
	addFinishedJob(t, db, jobs.Done, clock.Add(time.Minute))
	clock = clock.Add(2 * time.Minute)
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "drained", At: "09:00"}, nil, false); err != nil {
		t.Fatalf("turn the summary on: %v", err)
	}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick after turning it on: %v", err)
	}
	if got := target.requests(); len(got) != 0 {
		t.Fatalf("turning it on summarized work from before it was on: %d messages", len(got))
	}
	// Work finished after it was on is the first message's news.
	clock = clock.Add(time.Minute)
	addFinishedJob(t, db, jobs.Done, clock)
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick with finished work: %v", err)
	}
	got := target.requests()
	if len(got) != 1 {
		t.Fatalf("%d messages, want exactly one summary", len(got))
	}
	if !strings.HasPrefix(got[0].body.Message, "1 converted, ") {
		t.Errorf("message = %q; want it to start %q", got[0].body.Message, "1 converted, ")
	}
}

// TestDigestRunStopsWhenCancelled: main waits for Run to return before the store closes, so a stop must
// end it at once rather than on its next tick.
func TestDigestRunStopsWhenCancelled(t *testing.T) {
	s, db := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &Digest{Store: s, DB: db, Interval: time.Hour}
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	// Run ticks once before it waits, and only the first tick writes the window.
	eventually(t, "the first tick", func() bool {
		return !settings.Get(ctx, db, summarySentKey, digestState{}).WindowStart.IsZero()
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}

// TestDigestReadsTheTrashOnlyWhenSending: the trash is listed on the tick that sends a summary, and on
// no other. Listing sample-hashes every original in it, so a tick that sends nothing (off, a daily
// window before its time, a drained one while the queue is busy) must not pay for it.
func TestDigestReadsTheTrashOnlyWhenSending(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		sum  Summary
		busy bool
	}{
		{"off", Summary{Mode: "off", At: "09:00"}, false},
		{"daily before its time", Summary{Mode: "daily", At: "10:00"}, false},
		{"drained while the queue is busy", Summary{Mode: "drained", At: "09:00"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, db := newStore(t)
			target := &fakeTarget{}
			srv := httptest.NewServer(target)
			defer srv.Close()
			create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok3n", Events: []string{"batch.done"}})
			if _, _, err := s.SaveSettings(ctx, &c.sum, nil, false); err != nil {
				t.Fatalf("save the summary setting: %v", err)
			}
			clock := testNow
			reads := 0
			d := &Digest{Store: s, DB: db,
				Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
				Now:    func() time.Time { return clock },
				Trash:  func(context.Context) ([]safety.TrashEntry, error) { reads++; return nil, nil }}
			if err := d.Tick(ctx); err != nil {
				t.Fatalf("first tick: %v", err)
			}
			addFinishedJob(t, db, jobs.Done, clock.Add(time.Minute))
			var open int64
			if c.busy {
				open = addOpenJob(t, db)
			}
			for i := 0; i < 3; i++ {
				clock = clock.Add(time.Minute)
				if err := d.Tick(ctx); err != nil {
					t.Fatalf("tick %d: %v", i, err)
				}
			}
			if reads != 0 {
				t.Fatalf("a tick that sent no summary listed the trash %d times, want none", reads)
			}
			// Make the summary due: for off, turn it on (which starts a fresh window, so one job more
			// finished after that); for daily, reach its time; for drained, let the queue drain.
			switch c.sum.Mode {
			case "off":
				if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "drained", At: "09:00"}, nil, false); err != nil {
					t.Fatalf("turn the summary on: %v", err)
				}
				if err := d.Tick(ctx); err != nil {
					t.Fatalf("the tick that starts the fresh window: %v", err)
				}
				addFinishedJob(t, db, jobs.Done, clock.Add(30*time.Second))
			case "daily":
				clock = time.Date(clock.Year(), clock.Month(), clock.Day(), 10, 0, 0, 0, clock.Location())
			case "drained":
				if err := db.Tx(ctx, func(tx *sql.Tx) error {
					_, err := tx.Exec(`UPDATE jobs SET state = 'cancelled' WHERE id = ?`, open)
					return err
				}); err != nil {
					t.Fatalf("drain the queue: %v", err)
				}
			}
			clock = clock.Add(time.Minute)
			if err := d.Tick(ctx); err != nil {
				t.Fatalf("the tick that sends: %v", err)
			}
			if got := target.requests(); len(got) != 1 {
				t.Fatalf("%d messages, want exactly one summary (the trash was read %d times)", len(got), reads)
			}
			if reads != 1 {
				t.Errorf("the sending tick listed the trash %d times, want once", reads)
			}
		})
	}
}

// addFinishedJob puts one job that ended at finished into the database, which is all the summary reads.
func addFinishedJob(t *testing.T, db *store.DB, state jobs.State, finished time.Time) {
	t.Helper()
	addEndedJob(t, db, state, "", 0, 0, finished)
}

// addEndedJob puts one finished job in the database and answers its id. outcome and the two sizes are
// what the summary's saved bytes are read from; a failed or skipped job carries neither.
func addEndedJob(t *testing.T, db *store.DB, state jobs.State, outcome string, before, after int64, finished time.Time) int64 {
	t.Helper()
	var id int64
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO jobs
			(file_id, library_id, path, state, outcome, size_before, size_after, queued_at, started_at, finished_at)
			VALUES (1, 1, '/videos/x.mkv', ?, ?, ?, ?, ?, ?, ?)`,
			string(state), outcome, before, after, finished.UnixMilli(), finished.UnixMilli(), finished.UnixMilli())
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatalf("insert a finished job: %v", err)
	}
	return id
}

// addOpenJob puts one job waiting in the queue and answers its id: the queue is busy until it ends.
func addOpenJob(t *testing.T, db *store.DB) int64 {
	t.Helper()
	var id int64
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO jobs (file_id, library_id, path, state, queued_at)
			VALUES (2, 1, '/videos/y.mkv', 'waiting', ?)`, testNow.UnixMilli())
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatalf("insert a waiting job: %v", err)
	}
	return id
}

// trashOriginal settles jobID's swap with original in the library's trash folder: the file and the
// journal row safety.Journal.Trash reads, which is where the Dashboard's in-trash figures come from.
func trashOriginal(t *testing.T, db *store.DB, jobID int64, original string) {
	t.Helper()
	trash := filepath.Join(filepath.Dir(original), safety.TrashDir, filepath.Base(original))
	content := []byte("the original bytes")
	if err := os.MkdirAll(filepath.Dir(trash), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trash, content, 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(trash)
	if err != nil {
		t.Fatal(err)
	}
	j := safety.NewJournal(db)
	id, err := j.Begin(context.Background(), safety.Row{
		JobID: jobID, Original: original, Trash: trash, Staged: original + ".part", Final: original,
		Orig: safety.Ident{Size: fi.Size(), MTime: fi.ModTime().UnixNano(), Hash: sampleHash(content)},
		New:  safety.Ident{Size: 1, Hash: "new"},
	})
	if err != nil {
		t.Fatalf("begin a trash row: %v", err)
	}
	if err := j.SetState(context.Background(), id, safety.StateDone); err != nil {
		t.Fatalf("settle the trash row: %v", err)
	}
	// The digest counts what the list holds: if the row is not in it, the test would be testing nothing.
	entries, err := j.Trash(context.Background())
	listed := false
	for _, e := range entries {
		listed = listed || e.JobID == jobID
	}
	if err != nil || !listed {
		t.Fatalf("the trash does not list job %d: %v %+v", jobID, err, entries)
	}
}

// sampleHash is safety's sample hash of a file: its size, then up to 1 MiB from the start, the middle
// and the end. The trash lists a row only while its file still matches what the row recorded.
func sampleHash(content []byte) string {
	const sampleSize = 1 << 20
	h := sha256.New()
	fmt.Fprintf(h, "%d:", len(content))
	starts := []int64{0, int64(len(content))/2 - sampleSize/2, int64(len(content)) - sampleSize}
	for _, off := range starts {
		if off < 0 {
			off = 0
		}
		n := int64(sampleSize)
		if off+n > int64(len(content)) {
			n = int64(len(content)) - off
		}
		if n <= 0 {
			continue
		}
		h.Write(content[off : off+n])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestDigestLeavesAPutBackSavingOutOfTheSummary: a job whose swap was put back still counts as converted, but its
// saving is not in the summary's "smaller" figure, because the converted copy is gone.
func TestDigestLeavesAPutBackSavingOutOfTheSummary(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	defer srv.Close()
	create(t, s, NewTarget{Kind: KindWebhook, URL: srv.URL + "/hook/tok4n", Events: []string{"batch.done"}})
	if _, _, err := s.SaveSettings(ctx, &Summary{Mode: "drained", At: "09:00"}, nil, false); err != nil {
		t.Fatalf("save the summary setting: %v", err)
	}
	clock := testNow
	d := &Digest{Store: s, DB: db,
		Sender: &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}},
		Now:    func() time.Time { return clock }}
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	smaller := addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(time.Minute))
	trashOriginal(t, db, smaller, filepath.Join(t.TempDir(), "x.mkv"))
	// The swap was put back: its latest journal row is rolled_back.
	j := safety.NewJournal(db)
	rowID, err := j.Begin(ctx, safety.Row{JobID: smaller, Original: "/lib/x.mkv", Trash: "/trash/x.mkv",
		Staged: "/lib/x.staged.mkv", Final: "/lib/x.mkv", State: safety.StateMoving})
	if err != nil {
		t.Fatalf("journal row: %v", err)
	}
	if err := j.SetState(ctx, rowID, safety.StateRolledBack); err != nil {
		t.Fatalf("put back: %v", err)
	}
	clock = clock.Add(2 * time.Minute)
	if err := d.Tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	got := target.requests()
	if len(got) != 1 {
		t.Fatalf("%d messages, want exactly one summary", len(got))
	}
	if msg := got[0].body.Message; strings.Contains(msg, "1.5 GB smaller") || !strings.Contains(msg, "1 converted") {
		t.Errorf("message = %q; want one converted and no saving from the put-back job", msg)
	}
}

// TestDigestNetsASavedAndAReplacedBiggerResult: a smaller job (1.5 GB saved) and a bigger one the workflow replaced
// anyway (0.2 GB more) give a net 1.3 GB smaller. A batch of only replaced-anyway jobs says it grew.
func TestDigestNetsASavedAndAReplacedBiggerResult(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	clock := testNow
	d := &Digest{Store: s, DB: db, Now: func() time.Time { return clock }}
	smaller := addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(time.Minute))
	trashOriginal(t, db, smaller, filepath.Join(t.TempDir(), "x.mkv"))
	bigger := addEndedJob(t, db, jobs.Done, "bigger_replaced", 1_000_000_000, 1_200_000_000, clock.Add(2*time.Minute))
	trashOriginal(t, db, bigger, filepath.Join(t.TempDir(), "y.mkv"))
	c, err := d.batchOf(ctx, clock.Add(-time.Hour))
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if got := summaryMessage(c, clock, nil).Text; !strings.Contains(got, "1.3 GB smaller") {
		t.Errorf("net message = %q; want 1.3 GB smaller", got)
	}
}

// TestDigestLeavesOutBesideResults: a smaller job that replaced its original (1.5 GB) counts in the summary's saving;
// one saved next to the original (no journal row) is converted but freed nothing, so the summary says 1.5 GB, not 3.0.
func TestDigestLeavesOutBesideResults(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	clock := testNow
	d := &Digest{Store: s, DB: db, Now: func() time.Time { return clock }}
	replaced := addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(time.Minute))
	trashOriginal(t, db, replaced, filepath.Join(t.TempDir(), "x.mkv"))
	addEndedJob(t, db, jobs.Done, "smaller", 2_500_000_000, 1_000_000_000, clock.Add(2*time.Minute))
	c, err := d.batchOf(ctx, clock.Add(-time.Hour))
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if got := summaryMessage(c, clock, nil).Text; !strings.Contains(got, "1.5 GB smaller") || !strings.Contains(got, "2 converted") {
		t.Errorf("message = %q; want 2 converted and 1.5 GB smaller (the beside job freed nothing)", got)
	}
}
