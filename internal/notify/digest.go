// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// digestTick is how often the summary checks the clock and the queue. A drained summary goes out within
// this long of the queue emptying; the daily and weekly ones only need to arrive at their minute.
const digestTick = 30 * time.Second

// summarySentKey is where the summary keeps the two times its windows are counted from.
const summarySentKey = "notifications.summary.sent"

// digestState is the summary's window: when it started, and when it last sent. The first is the first
// tick after this row appeared, so a fresh install never summarizes work that happened before it. Mode
// is the setting the window was last read under, so turning the summary back on can start a fresh one.
type digestState struct {
	WindowStart time.Time `json:"windowStart"`
	LastSent    time.Time `json:"lastSent"`
	Mode        string    `json:"mode"`
}

// Digest sends the summary of finished work (page 11's Summary). Off sends nothing. Drained sends once
// the queue is empty and something finished since the last summary, and waits while the queue is busy.
// Daily sends at or after its time, once a day; weekly sends on a Monday at its time. A day or a week
// with nothing finished moves the window on without a message.
type Digest struct {
	Store  *Store
	DB     *store.DB
	Sender *Sender
	// Interval is how often Run ticks. Zero means digestTick.
	Interval time.Duration
	// Now is the clock a summary's time comes from, and the local time its day and its time "at" are
	// read in. nil means time.Now.
	Now func() time.Time
	// Stderr receives one line per failed check or send. A line names the event and the target's id,
	// never the address.
	Stderr io.Writer
	// Trash lists the originals the safety journal still holds in the trash. nil means a fresh journal
	// over DB. Only a tick that sends a summary reads it: listing sample-hashes every original it holds,
	// so a daily or weekly window counts that cost once, not on every tick. A test counts the calls.
	Trash func(ctx context.Context) ([]safety.TrashEntry, error)
}

// Run ticks until ctx is done. A check that fails says so, and the next tick tries again.
func (d *Digest) Run(ctx context.Context) {
	interval := d.Interval
	if interval <= 0 {
		interval = digestTick
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := d.Tick(ctx); err != nil && ctx.Err() == nil {
			d.note("check the summary: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick checks once whether the summary is due and sends it when it is. Run calls it on every tick; a
// test calls it directly, so no test waits on a timer.
func (d *Digest) Tick(ctx context.Context) error {
	sum, linkBase, err := d.Store.Settings(ctx)
	if err != nil {
		return fmt.Errorf("read the summary setting: %w", err)
	}
	state := settings.Get(ctx, d.DB, summarySentKey, digestState{})
	now := d.now()
	if state.WindowStart.IsZero() {
		// The first tick starts the window: work finished before the summary was ever checked is not news.
		return d.save(ctx, digestState{WindowStart: now, LastSent: now, Mode: sum.Mode})
	}
	if state.Mode != sum.Mode {
		// Turning the summary back on starts a fresh window, so the first message never reports work from
		// before it was turned on. Any other change keeps the window: it was never off.
		if state.Mode == "off" {
			state.LastSent = now
		}
		state.Mode = sum.Mode
		if err := d.save(ctx, state); err != nil {
			return err
		}
	}
	converted, failed, err := d.finishedCount(ctx, state.LastSent)
	if err != nil {
		return err
	}
	empty, err := d.queueEmpty(ctx)
	if err != nil {
		return err
	}
	// The batch is what the summary can report: converted and failed. A skipped job is not in the line, so a
	// window with only skips has nothing to say and moves on like an empty one.
	finished := converted + failed
	if !summaryDue(sum, now, state.LastSent, empty, finished) {
		return nil
	}
	// The window moves on whether or not there is something to say, and before the send: an empty day
	// sends no message, a target that did not answer is not asked again every tick, and the next summary
	// counts from now.
	if finished == 0 {
		state.LastSent = now
		return d.save(ctx, state)
	}
	// The line's sizes and its trash list are read here, only on the tick that sends: listing the trash
	// sample-hashes every original it holds, so a tick that sends nothing never pays for it. A read that
	// fails leaves the window where it was, and the next tick tries again.
	c, err := d.batchOf(ctx, state.LastSent)
	if err != nil {
		return err
	}
	state.LastSent = now
	if err := d.save(ctx, state); err != nil {
		return err
	}
	d.send(ctx, summaryMessage(c, now, linkBase))
	return nil
}

// summaryDue says whether the summary's moment has arrived. For daily and weekly that is the clock:
// finished says nothing about it, because the window must move on even when there is nothing to say.
// For drained the queue must be empty and something must have finished.
func summaryDue(sum Summary, now, lastSent time.Time, queueEmpty bool, finished int) bool {
	switch sum.Mode {
	case "drained":
		return queueEmpty && finished > 0
	case "daily":
		at := atOn(now, sum.At)
		return !now.Before(at) && lastSent.Before(at)
	case "weekly":
		if now.Weekday() != time.Monday {
			return false
		}
		at := atOn(now, sum.At)
		return !now.Before(at) && lastSent.Before(at)
	}
	return false
}

// atOn is the summary's time on now's own day, in now's location. checkSummary has already made it HH:MM.
func atOn(now time.Time, at string) time.Time {
	t, err := time.ParseInLocation("15:04", at, now.Location())
	if err != nil {
		// checkSummary refuses a time this cannot read, so this is not a saved value's shape. A time it
		// cannot read is never due, rather than due every tick.
		return now.Add(24 * time.Hour)
	}
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
}

// digestCounts is the batch a summary reports: the jobs that ended since the last summary, and what
// they meant for the library's size and its trash. saved and waiting are read by batchOf, only on the
// tick that sends; the due check uses finishedCount's numbers alone.
type digestCounts struct {
	// converted are the done jobs, as the Dashboard's Converted number counts them.
	converted int
	// saved is the bytes those jobs shrank the library by: size before minus size after, summed over the
	// done jobs that came out smaller (each never below zero, as the Dashboard's Freed counts it) and the bigger ones the
	// workflow replaced anyway, which count negative.
	saved int64
	// waiting are the done jobs in this window whose original is still in the trash: the line is one
	// batch, so a copy a job trashed before the window is not in it. (The Dashboard's In the trash figure
	// is the all-time one, a different number on purpose.)
	waiting int
	failed  int
}

// finishedCount counts the done and failed jobs that ended after since. It is all summaryDue needs, and
// it is cheap, so Tick asks it on every tick: a cancelled job is left out (the person ended it, so it is
// not work a summary reports), and no size or trash is read.
func (d *Digest) finishedCount(ctx context.Context, since time.Time) (converted, failed int, err error) {
	rows, err := d.DB.Read().QueryContext(ctx,
		`SELECT state, COUNT(*) FROM jobs WHERE finished_at > ? AND state IN (?, ?) GROUP BY state`,
		since.UnixMilli(), string(jobs.Done), string(jobs.Failed))
	if err != nil {
		return 0, 0, fmt.Errorf("count the finished jobs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return 0, 0, fmt.Errorf("count the finished jobs: %w", err)
		}
		switch jobs.State(state) {
		case jobs.Done:
			converted = n
		case jobs.Failed:
			failed = n
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("count the finished jobs: %w", err)
	}
	return converted, failed, nil
}

// batchOf reads the line a summary is about to send: the jobs that ended after since, their sizes, and
// this batch's originals the safety journal still lists in the trash. Waiting is the journal's own
// membership, so a copy that has gone missing is not waiting, but only this window's copies, since the
// line reports one batch.
func (d *Digest) batchOf(ctx context.Context, since time.Time) (digestCounts, error) {
	var c digestCounts
	rows, err := d.DB.Read().QueryContext(ctx,
		`SELECT id, state, COALESCE(outcome, ''), size_before, size_after, `+safety.ReplacedSQL("jobs.id")+` FROM jobs
			WHERE finished_at > ? AND state IN (?, ?)`,
		since.UnixMilli(), string(jobs.Done), string(jobs.Failed))
	if err != nil {
		return c, fmt.Errorf("read the finished jobs: %w", err)
	}
	defer rows.Close()
	done := map[int64]bool{}
	for rows.Next() {
		var id int64
		var state, outcome string
		var before, after sql.NullInt64
		var replaced int
		if err := rows.Scan(&id, &state, &outcome, &before, &after, &replaced); err != nil {
			return c, fmt.Errorf("read the finished jobs: %w", err)
		}
		switch jobs.State(state) {
		case jobs.Done:
			c.converted++
			done[id] = true
			// Only a job that replaced its original saved space: one put back has its original in place again,
			// and a next-to or folder save never removed it.
			// A result replaced on purpose (bigger_replaced) is counted as a negative saving, so the total is honest.
			if (outcome == "smaller" || outcome == "bigger_replaced") && before.Valid && after.Valid && replaced == 1 {
				if s := before.Int64 - after.Int64; s > 0 || outcome == "bigger_replaced" {
					c.saved += s
				}
			}
		case jobs.Failed:
			c.failed++
		}
	}
	if err := rows.Err(); err != nil {
		return c, fmt.Errorf("read the finished jobs: %w", err)
	}
	if len(done) == 0 {
		return c, nil
	}
	entries, err := d.trash(ctx)
	if err != nil {
		return c, fmt.Errorf("read the trash: %w", err)
	}
	seen := map[int64]bool{}
	for _, e := range entries {
		if done[e.JobID] && !seen[e.JobID] {
			seen[e.JobID] = true
			c.waiting++
		}
	}
	return c, nil
}

// trash lists what the safety journal still holds in the trash: the Dashboard's own list, or a test's.
func (d *Digest) trash(ctx context.Context) ([]safety.TrashEntry, error) {
	if d.Trash != nil {
		return d.Trash(ctx)
	}
	return safety.NewJournal(d.DB).Trash(ctx)
}

// queueEmpty says whether nothing is waiting, retrying or running. The drained summary speaks once the
// work has drained, so an idle queue is its moment.
func (d *Digest) queueEmpty(ctx context.Context) (bool, error) {
	var n int
	err := d.DB.Read().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE state IN (?, ?, ?)`,
		string(jobs.Waiting), string(jobs.RetryWait), string(jobs.Running)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("read the queue: %w", err)
	}
	return n == 0, nil
}

// summaryMessage is what a summary sends (L-NOT-49): the batch line, first the converted, and the Jobs
// page's link. GB is 1e9 bytes, one decimal. A batch that came out net bigger (only when the workflow replaced bigger
// results on purpose) says "GB bigger", not a negative "smaller".
func summaryMessage(c digestCounts, at time.Time, linkBase *string) Message {
	change := fmt.Sprintf("%.1f GB smaller", float64(c.saved)/1e9)
	if c.saved < 0 {
		change = fmt.Sprintf("%.1f GB bigger", float64(-c.saved)/1e9)
	}
	msg := Message{
		Code: "batch.done",
		Name: eventName("batch.done"),
		Text: fmt.Sprintf("%d converted, %s, %d waiting to be freed, %d failed.",
			c.converted, change, c.waiting, c.failed),
		At: at,
	}
	if linkBase != nil {
		msg.Link = strings.TrimRight(*linkBase, "/") + "/jobs"
	}
	return msg
}

// send posts msg to every enabled target subscribed to it, one after another, and records each answer
// on the target as a delivery does. A summary goes to a handful of targets at most, so its own tick is
// enough: it does not need the bus's per-target queues.
func (d *Digest) send(ctx context.Context, msg Message) {
	targets, err := d.Store.List(ctx)
	if err != nil {
		d.note("read the notification targets: %v", err)
		return
	}
	sender := d.Sender
	if sender == nil {
		sender = &Sender{}
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		if !t.Enabled || !lists(t.Events, msg.Code) {
			continue
		}
		// The opened target is what is sent: a change made since the list read must not be bypassed.
		sv, err := d.Store.open(ctx, t.ID)
		if err != nil {
			d.note("open target %s: %v", t.ID, err)
			continue
		}
		if !sv.Enabled || !lists(sv.Events, msg.Code) {
			continue
		}
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		ok, said := sender.Send(sctx, sv.Kind, sv.URL, msg)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err := d.Store.record(ctx, t.ID, ok, said, d.now()); err != nil {
			d.note("record the send to %s: %v", t.ID, err)
		}
		if !ok {
			d.note("send %s to %s: %s", msg.Code, t.ID, said)
		}
	}
}

func (d *Digest) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// save writes the window. The tick is the only writer, so there is no read-modify-write to lose.
func (d *Digest) save(ctx context.Context, st digestState) error {
	err := d.DB.Tx(ctx, func(tx *sql.Tx) error { return putJSON(ctx, tx, summarySentKey, st) })
	if err != nil {
		return fmt.Errorf("save the summary's window: %w", err)
	}
	return nil
}

// note writes one line about a summary. Callers pass only ids and fixed sentences: an address never
// reaches a log.
func (d *Digest) note(format string, args ...any) {
	out := d.Stderr
	if out == nil {
		out = os.Stderr
	}
	fmt.Fprintf(out, "notify: "+format+"\n", args...)
}
