// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// nextEvent waits for the first frame with one of the given event names.
func nextEvent(t *testing.T, frames <-chan sseFrame, d time.Duration, kinds ...string) sseFrame {
	t.Helper()
	return nextWhere(t, frames, d, strings.Join(kinds, " or "), func(f sseFrame) bool {
		for _, k := range kinds {
			if f.event == k {
				return true
			}
		}
		return false
	})
}

// waitPing waits for a ping, which the stream writes only after it has subscribed. A live-only frame emitted before
// that is lost, so a test that sends one waits here first. The caller shortens pingEvery.
func waitPing(t *testing.T, frames <-chan sseFrame) {
	t.Helper()
	nextEvent(t, frames, 5*time.Second, "ping")
}

// TestGlobalStreamSendsSummaryOnAChange: every queue transition asks the shell to refetch its counts, live only.
func TestGlobalStreamSendsSummaryOnAChange(t *testing.T) {
	f := newJobsFixture(t)
	f.e.srv.pingEvery = 20 * time.Millisecond
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	if _, err := f.q.Cancel(context.Background(), f.waiting); err != nil {
		t.Fatal(err)
	}
	fr := nextEvent(t, frames, 5*time.Second, "summary")
	if fr.id != "" {
		t.Fatalf("summary frame has id %q; a live frame carries none", fr.id)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(fr.data), &data); err != nil || data["id"] != nil {
		t.Fatalf("summary data = %s; want {\"id\":null}", fr.data)
	}
}

// TestGlobalStreamSendsChangedFrames: a changed frame names its thing, or the whole page with null, has no id line,
// and never reaches the stored log.
func TestGlobalStreamSendsChangedFrames(t *testing.T) {
	f := newJobsFixture(t)
	f.e.srv.pingEvery = 20 * time.Millisecond
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	f.e.bus.Changed(events.KindWorkerChanged, "w1")
	if fr := nextEvent(t, frames, 5*time.Second, "worker.changed"); fr.id != "" || fr.data != `{"id":"w1"}` {
		t.Fatalf("worker.changed frame = %+v; want no id and the worker's id", fr)
	}

	f.e.bus.Changed(events.KindSettingsChanged, "")
	if fr := nextEvent(t, frames, 5*time.Second, "settings.changed"); fr.id != "" || fr.data != `{"id":null}` {
		t.Fatalf("settings.changed frame = %+v; want no id and null", fr)
	}

	rec := f.get("/api/v2/log?detail=1&limit=200")
	var page struct {
		Items []struct {
			Kind string `json:"kind"`
		} `json:"items"`
	}
	decodeInto(t, rec, &page)
	for _, it := range page.Items {
		if events.IsChanged(events.Kind(it.Kind)) {
			t.Fatalf("the System log lists the live-only frame %q", it.Kind)
		}
	}
}

// TestLogCountsFollowsTheStoredError: /summary's newErrors is a live query, so the frame must come only after the
// error is in the table — a page that refetches on it sees the new count (contract v4.1).
func TestLogCountsFollowsTheStoredError(t *testing.T) {
	f := newJobsFixture(t)
	f.e.srv.pingEvery = 20 * time.Millisecond
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	newErrors := func() int {
		rec := f.get("/api/v2/summary")
		var s struct {
			NewErrors int `json:"newErrors"`
		}
		decodeInto(t, rec, &s)
		return s.NewErrors
	}
	before := newErrors()
	if err := f.e.bus.Emit(events.Event{Kind: events.KindNote, Level: events.LevelError, Source: "safety",
		Message: "an error line"}); err != nil {
		t.Fatal(err)
	}
	if fr := nextEvent(t, frames, 5*time.Second, "log.counts"); fr.id != "" || fr.data != `{"id":null}` {
		t.Fatalf("log.counts frame = %+v; want no id and null", fr)
	}
	if got := newErrors(); got != before+1 {
		t.Fatalf("newErrors = %d when the frame arrived; want %d", got, before+1)
	}
}
