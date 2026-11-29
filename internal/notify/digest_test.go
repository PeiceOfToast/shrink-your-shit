// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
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

// addFinishedJob puts one job that ended at finished into the database, which is all the summary reads.
func addFinishedJob(t *testing.T, db *store.DB, state jobs.State, finished time.Time) {
	t.Helper()
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO jobs (file_id, library_id, path, state, queued_at, finished_at)
			VALUES (1, 1, '/videos/x.mkv', ?, ?, ?)`, string(state), finished.UnixMilli(), finished.UnixMilli())
		return err
	}); err != nil {
		t.Fatalf("insert a finished job: %v", err)
	}
}
