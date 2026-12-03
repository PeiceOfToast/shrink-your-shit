// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// emitApp writes an app-wide line and waits until the table has it, because the log stream reads stored rows only.
func emitApp(t *testing.T, e *env, source, msg string) int64 {
	t.Helper()
	if err := e.bus.Emit(events.Event{Kind: events.KindNote, Level: events.LevelInfo, Source: source, Message: msg}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		evs, _, err := e.bus.Query(ctx, events.Filter{AppOnly: true, Text: msg}, events.Page{Limit: 1, Newest: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) > 0 {
			return evs[0].RowID
		}
	}
	t.Fatalf("the app line %q never reached the table", msg)
	return 0
}

// nextWhere waits for the first frame match accepts, failing after d. A loop that only checks each frame never ends
// on a missing one while a ping keeps arriving, so every wait here carries its own deadline.
func nextWhere(t *testing.T, frames <-chan sseFrame, d time.Duration, what string, match func(sseFrame) bool) sseFrame {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatalf("the stream ended while waiting for %s", what)
			}
			if match(fr) {
				return fr
			}
		case <-deadline:
			t.Fatalf("no %s within %v", what, d)
		}
	}
}

// newEnvServer serves an env's routes over real HTTP, with the streams stopped before the server closes.
func newEnvServer(t *testing.T, e *env) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(e.srv)
	t.Cleanup(ts.Close)
	t.Cleanup(e.srv.CloseStreams)
	return ts
}

// TestLogStreamReplaysAfterAndResumes: the stream's lines are the log list's objects, ids are row ids, ?after= replays
// what came after it, and Last-Event-ID resumes the same way.
func TestLogStreamReplaysAfterAndResumes(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ts := newEnvServer(t, e)
	id1 := emitApp(t, e, "settings", "first line")
	id2 := emitApp(t, e, "settings", "second line")

	frames, body := openStream(t, ts, cookie.String(), "/api/v2/log/stream?after=0", "")
	defer body.Close()
	first := strconv.FormatInt(id1, 10)
	got1 := nextWhere(t, frames, 5*time.Second, "the first line", func(f sseFrame) bool {
		if f.event != "log" {
			t.Fatalf("replay frame = %q; want log", f.event)
		}
		return f.id == first
	})
	if !strings.Contains(got1.data, "first line") {
		t.Fatalf("first line data = %s", got1.data)
	}
	got2 := nextWhere(t, frames, 5*time.Second, "the second line", func(f sseFrame) bool {
		return f.id == strconv.FormatInt(id2, 10)
	})
	if !strings.Contains(got2.data, "second line") {
		t.Fatalf("second line data = %s", got2.data)
	}

	// The frame is the list's object, field for field.
	var streamed map[string]any
	if err := json.Unmarshal([]byte(got2.data), &streamed); err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodGet, "/api/v2/log?limit=200", "", withSession(cookie), false)
	var page struct {
		Items []map[string]any `json:"items"`
	}
	decodeInto(t, rec, &page)
	var listed map[string]any
	for _, it := range page.Items {
		if seq, _ := it["seq"].(float64); int64(seq) == id2 {
			listed = it
			break
		}
	}
	if listed == nil {
		t.Fatalf("the log list has no line %d", id2)
	}
	if !reflect.DeepEqual(streamed, listed) {
		t.Fatalf("streamed line = %v; the list's = %v", streamed, listed)
	}

	// Last-Event-ID resumes after the first line: the second is replayed, the first is not.
	resumed, body2 := openStream(t, ts, cookie.String(), "/api/v2/log/stream", first)
	defer body2.Close()
	fr := nextWhere(t, resumed, 5*time.Second, "the resumed second line", func(f sseFrame) bool {
		return f.id == strconv.FormatInt(id2, 10)
	})
	if !strings.Contains(fr.data, "second line") {
		t.Fatalf("resumed frame = %+v; want the second line", fr)
	}
}

// TestLogStreamGoesLive: a line written after the stream opened arrives on it, without a reconnect.
func TestLogStreamGoesLive(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ts := newEnvServer(t, e)

	frames, body := openStream(t, ts, cookie.String(), "/api/v2/log/stream", "")
	defer body.Close()
	id := emitApp(t, e, "settings", "a live line")
	fr := nextWhere(t, frames, 5*time.Second, "the live line", func(f sseFrame) bool {
		return strings.Contains(f.data, "a live line")
	})
	if fr.id != strconv.FormatInt(id, 10) || fr.event != "log" {
		t.Fatalf("live frame = %+v; want log id %d", fr, id)
	}
}

// TestLogStreamCarriesAppLinesOnly: a job's lines belong to its own log, so the System log's stream never sends one.
func TestLogStreamCarriesAppLinesOnly(t *testing.T) {
	f := newJobsFixture(t)
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/log/stream?after=0", "")
	defer body.Close()
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatal("the stream ended")
			}
			if fr.event != "log" {
				t.Fatalf("frame = %q; want log", fr.event)
			}
			var data map[string]any
			if err := json.Unmarshal([]byte(fr.data), &data); err != nil {
				t.Fatal(err)
			}
			if data["jobId"] != nil {
				t.Fatalf("the log stream sent a job's line: %s", fr.data)
			}
		case <-deadline:
			return // the fixture's job lines never appeared
		}
	}
}

// TestLogStreamFollowsDetail: a debug line is stored but hidden by default, exactly as the list hides it, and
// detail=1 shows it.
func TestLogStreamFollowsDetail(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ts := newEnvServer(t, e)
	// The bus never writes debug events unless it is opened for them, so this line goes in by hand.
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO events(seq, ts, level, kind, source, message, keep)
			VALUES(9001, 1, 'debug', 'note', 'settings', 'a debug line', 'log')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	frames, body := openStream(t, ts, cookie.String(), "/api/v2/log/stream?after=0", "")
	defer body.Close()
	select {
	case fr := <-frames:
		t.Fatalf("the default stream sent %+v; a debug line stays hidden", fr)
	case <-time.After(300 * time.Millisecond):
	}

	shown, body2 := openStream(t, ts, cookie.String(), "/api/v2/log/stream?after=0&detail=1", "")
	defer body2.Close()
	fr := nextWhere(t, shown, 5*time.Second, "the debug line", func(f sseFrame) bool {
		return strings.Contains(f.data, "a debug line") && strings.Contains(f.data, `"level":"debug"`)
	})
	if fr.event != "log" || fr.id == "" {
		t.Fatalf("debug frame = %+v; want a log line with its id", fr)
	}
}

// TestLogStreamRefusesBadInputAndSignOut: same sign-in gate as the rest of the app, and a bad detail or after is a 400.
func TestLogStreamRefusesBadInputAndSignOut(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	if rec := e.do(http.MethodGet, "/api/v2/log/stream", "", nil, false); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d, want 401", rec.Code)
	}
	for path, field := range map[string]string{
		"/api/v2/log/stream?detail=2":   "detail",
		"/api/v2/log/stream?after=soon": "after",
	} {
		rec := e.do(http.MethodGet, path, "", withSession(cookie), false)
		if code, _, raw := errorBody(t, rec); rec.Code != http.StatusBadRequest || code != "invalid_setting" || raw["field"] != field {
			t.Errorf("%s: %d %s field %v; want 400 invalid_setting on %s", path, rec.Code, code, raw["field"], field)
		}
	}
}

// TestLogStreamPings: a quiet stream is kept open the way the event stream is.
func TestLogStreamPings(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := newEnvServer(t, e)

	frames, body := openStream(t, ts, cookie.String(), "/api/v2/log/stream", "")
	defer body.Close()
	if fr := nextEvent(t, frames, 5*time.Second, "ping"); fr.id != "" || fr.data != "{}" {
		t.Fatalf("ping = %+v; want no id and data {}", fr)
	}
}
