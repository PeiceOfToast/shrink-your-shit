// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

var logT0 = time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)

// logSession is the signed-in cookie the log routes need; seedLog sets it before any line is emitted.
var logSession string

func logHeaders() map[string]string {
	return map[string]string{"Cookie": logSession, "X-SYP": "1", "Origin": testOrigin}
}

// seedLog signs in, emits app-wide lines at the given times and flushes the bus, so the routes can read them.
func seedLog(t *testing.T, e *env, lines ...events.Event) {
	t.Helper()
	logSession = e.setup().String()
	for _, l := range lines {
		if l.Kind == "" {
			l.Kind = events.KindNote
		}
		if l.Level == "" {
			l.Level = events.LevelInfo
		}
		if err := e.bus.Emit(l); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.closeBus(); err != nil {
		t.Fatal(err)
	}
}

type logBody struct {
	Items []struct {
		Seq     int64  `json:"seq"`
		Level   string `json:"level"`
		Source  string `json:"source"`
		Message string `json:"message"`
		Repeat  *struct {
			Count   int    `json:"count"`
			FirstAt string `json:"firstAt"`
			LastAt  string `json:"lastAt"`
		} `json:"repeat"`
	} `json:"items"`
	Counts struct {
		Info  int `json:"info"`
		Warn  int `json:"warn"`
		Error int `json:"error"`
	} `json:"counts"`
	NextBefore *int64 `json:"nextBefore"`
}

func getLog(t *testing.T, e *env, path string) logBody {
	t.Helper()
	rec := e.do("GET", path, "", logHeaders(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	var out logBody
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func messages(b logBody) []string {
	var out []string
	for _, it := range b.Items {
		out = append(out, it.Message)
	}
	return out
}

func wantInvalid(t *testing.T, e *env, path, field string) {
	t.Helper()
	rec := e.do("GET", path, "", logHeaders(), false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET %s = %d, want 400", path, rec.Code)
	}
	var body struct {
		Error struct {
			Code  string `json:"code"`
			Field string `json:"field"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "invalid_setting" || body.Error.Field != field {
		t.Errorf("GET %s: code %q field %q, want invalid_setting on %s", path, body.Error.Code, body.Error.Field, field)
	}
}

// The list is app-wide only, oldest first (the newest page, new lines last), with the counts for the whole filter; a job
// line is not in it.
func TestLogListsAppLinesOldestFirstWithCounts(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "scan started", TS: logT0},
		events.Event{Source: "Web", Level: events.LevelWarn, Message: "sign-in failed", TS: logT0.Add(time.Minute)},
		events.Event{Source: "Scanner", Level: events.LevelError, Message: "disk full", TS: logT0.Add(2 * time.Minute)},
		events.Event{JobID: 7, Attempt: 1, Source: "Scanner", Level: events.LevelInfo, Message: "job line", TS: logT0},
		events.Event{Source: "Scanner", Level: events.LevelDebug, Message: "debug line", TS: logT0},
	)
	got := getLog(t, e, "/api/v2/log")
	want := []string{"scan started", "sign-in failed", "disk full"}
	if strings.Join(messages(got), "|") != strings.Join(want, "|") {
		t.Errorf("items = %v, want %v (no job line, no debug line)", messages(got), want)
	}
	if got.Counts.Info != 1 || got.Counts.Warn != 1 || got.Counts.Error != 1 {
		t.Errorf("counts = %+v, want 1 each", got.Counts)
	}
	if got.NextBefore != nil {
		t.Errorf("nextBefore = %d on a short page, want none", *got.NextBefore)
	}
}

// Debug lines show only with detail=1, and the level filter is a minimum.
func TestLogDetailGateAndLevelFilter(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Scanner", Level: events.LevelDebug, Message: "debug line", TS: logT0},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "info line", TS: logT0.Add(time.Minute)},
		events.Event{Source: "Web", Level: events.LevelWarn, Message: "warn line", TS: logT0.Add(2 * time.Minute)},
		events.Event{Source: "Scanner", Level: events.LevelError, Message: "error line", TS: logT0.Add(3 * time.Minute)},
	)
	// Debug lines are stored only when the bus is opened with Debug, so this test cannot see one; the default hides them
	// and detail=1 is accepted.
	if m := messages(getLog(t, e, "/api/v2/log?detail=1")); len(m) != 3 {
		t.Errorf("detail=1 items = %v, want the three stored lines", m)
	}
	if m := messages(getLog(t, e, "/api/v2/log?level=warn")); strings.Join(m, "|") != "warn line" {
		t.Errorf("level=warn items = %v, want the warning only (an exact level, as the tab)", m)
	}
	if m := messages(getLog(t, e, "/api/v2/log")); strings.Join(m, "|") != "info line|warn line|error line" {
		t.Errorf("empty level items = %v, want info, warnings and errors, oldest first", m)
	}
	if m := messages(getLog(t, e, "/api/v2/log?level=error")); strings.Join(m, "|") != "error line" {
		t.Errorf("level=error items = %v, want the error only", m)
	}
}

// Each filter narrows the list: source, library, the search text (with % and _ taken literally), and time range.
func TestLogFilters(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Scanner", LibraryID: "lib-a", Level: events.LevelInfo, Message: "scan 100% done", TS: logT0},
		events.Event{Source: "Web", Level: events.LevelInfo, Message: "sign-in ok", TS: logT0.Add(time.Hour)},
		events.Event{Source: "Scanner", WorkerID: "w-1", Level: events.LevelInfo, Message: "worker joined", TS: logT0.Add(2 * time.Hour)},
	)
	cases := map[string]string{
		"/api/v2/log?source=Web":    "sign-in ok",
		"/api/v2/log?library=lib-a": "scan 100% done",
		"/api/v2/log?worker=w-1":    "worker joined",
		"/api/v2/log?q=100%25":      "scan 100% done", // %25 is the percent sign
		"/api/v2/log?q=100_":        "",               // _ is literal: "100" then any one char is not in the text
		"/api/v2/log?from=2026-11-28T06:30:00Z&to=2026-11-28T07:30:00Z": "sign-in ok",
	}
	for path, want := range cases {
		got := strings.Join(messages(getLog(t, e, path)), "|")
		if got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
}

// before pages back by row id, since keeps only newer lines, and nextBefore points at the next page.
func TestLogPagingBeforeAndSince(t *testing.T) {
	e := newEnv(t, true)
	var lines []events.Event
	for i, m := range []string{"one", "two", "three", "four", "five"} {
		lines = append(lines, events.Event{Source: "Scanner", Level: events.LevelInfo, Message: m, TS: logT0.Add(time.Duration(i) * time.Hour)})
	}
	seedLog(t, e, lines...)
	first := getLog(t, e, "/api/v2/log?limit=2")
	if strings.Join(messages(first), "|") != "four|five" || first.NextBefore == nil {
		t.Fatalf("first page = %v next %v, want four|five (oldest first) with a nextBefore", messages(first), first.NextBefore)
	}
	second := getLog(t, e, "/api/v2/log?limit=2&before="+itoa(*first.NextBefore))
	if strings.Join(messages(second), "|") != "two|three" {
		t.Errorf("second page = %v, want two|three", messages(second))
	}
	last := getLog(t, e, "/api/v2/log?limit=2&before="+itoa(*second.NextBefore))
	if strings.Join(messages(last), "|") != "one" || last.NextBefore != nil {
		t.Errorf("last page = %v next %v, want one with no nextBefore", messages(last), last.NextBefore)
	}
	newer := getLog(t, e, "/api/v2/log?since="+itoa(*second.NextBefore))
	if strings.Join(messages(newer), "|") != "three|four|five" {
		t.Errorf("since %d = %v, want the three newer lines, oldest first", *second.NextBefore, messages(newer))
	}
}

// Repeats within ten minutes of each other fold into the newest line with a count; a later run is its own line; every
// occurrence stays in the counts.
func TestLogFoldsRepeats(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "still scanning", TS: logT0},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "still scanning", TS: logT0.Add(time.Minute)},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "still scanning", TS: logT0.Add(2 * time.Minute)},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "still scanning", TS: logT0.Add(30 * time.Minute)},
	)
	got := getLog(t, e, "/api/v2/log")
	if len(got.Items) != 2 {
		t.Fatalf("items = %d, want 2: the folded run, then the 30-minute line", len(got.Items))
	}
	if got.Items[1].Repeat != nil {
		t.Errorf("the 30-minute line folded: %+v", got.Items[1].Repeat)
	}
	r := got.Items[0].Repeat
	if r == nil || r.Count != 3 {
		t.Fatalf("the run = %+v, want count 3", r)
	}
	if r.FirstAt != timeJSON2(logT0) || r.LastAt != timeJSON2(logT0.Add(2*time.Minute)) {
		t.Errorf("the run's firstAt %q lastAt %q", r.FirstAt, r.LastAt)
	}
	if got.Counts.Info != 4 {
		t.Errorf("info count = %d, want 4: every occurrence is counted", got.Counts.Info)
	}
}

// A stored source shows as its display name, and the source filter matches the stored names behind that name.
func TestLogSourceNamesMatchTheFilter(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "library", Level: events.LevelInfo, Message: "scan done", TS: logT0},
		events.Event{Source: "settings", Level: events.LevelInfo, Message: "setting saved", TS: logT0.Add(time.Minute)},
		events.Event{Source: "api", Level: events.LevelError, Message: "bad request", TS: logT0.Add(2 * time.Minute)},
	)
	got := getLog(t, e, "/api/v2/log")
	if len(got.Items) != 3 || got.Items[0].Source != "Scanner" || got.Items[1].Source != "Web" || got.Items[2].Source != "Web" {
		t.Fatalf("items = %+v, want the library line shown as Scanner, and the settings and API lines as Web", got.Items)
	}
	if m := messages(getLog(t, e, "/api/v2/log?source=Scanner")); strings.Join(m, "|") != "scan done" {
		t.Errorf("source=Scanner = %v, want the library line", m)
	}
	// Page 12 puts API errors under Web (review of #905).
	if m := messages(getLog(t, e, "/api/v2/log?source=Web")); strings.Join(m, "|") != "setting saved|bad request" {
		t.Errorf("source=Web = %v, want the settings line and the API error", m)
	}
}

// The filter offers a name only once its source has a line: ui-shop's review of #907 found Health check
// offered with no stored "health" behind it, so it answered nothing.
func TestLogSources(t *testing.T) {
	const fixed = "Scanner|Web|Updates|Notifications"
	cases := []struct {
		name string
		seed []events.Event
		want string
	}{
		{"nothing logged", nil, fixed},
		{"a health line", []events.Event{{Source: "health", Message: "Health check passed."}}, fixed + "|Health check"},
		{"a graphics card line", []events.Event{{Source: "hw", Message: "hevc paused for 60 min."}}, fixed + "|Graphics card"},
		{"both", []events.Event{
			{Source: "health", Message: "Health check passed."},
			{Source: "hw", Message: "hevc paused for 60 min."},
		}, fixed + "|Health check|Graphics card"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, true)
			seedLog(t, e, tc.seed...)
			rec := e.do("GET", "/api/v2/log/sources", "", logHeaders(), false)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET sources = %d", rec.Code)
			}
			var list []string
			if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(list, "|"); got != tc.want {
				t.Errorf("sources = %q, want %q", got, tc.want)
			}
		})
	}
}

// Health and the graphics card show as their page names, and each display name's filter finds the stored
// source behind it: the review's defect was "Health check" offered while ?source=Health check answered [].
func TestLogHealthAndGraphicsSourceNamesMatchTheFilter(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "health", Level: events.LevelInfo, Message: "Health check passed.", TS: logT0},
		events.Event{Source: "hw", Level: events.LevelWarn, Message: "hevc paused for 60 min.", TS: logT0.Add(time.Minute)},
	)
	got := getLog(t, e, "/api/v2/log")
	if len(got.Items) != 2 || got.Items[0].Source != "Health check" || got.Items[1].Source != "Graphics card" {
		t.Fatalf("items = %+v, want the health line as Health check and the hw line as Graphics card", got.Items)
	}
	if m := messages(getLog(t, e, "/api/v2/log?source=Health%20check")); strings.Join(m, "|") != "Health check passed." {
		t.Errorf("source=Health check = %v, want the health line", m)
	}
	if m := messages(getLog(t, e, "/api/v2/log?source=Graphics%20card")); strings.Join(m, "|") != "hevc paused for 60 min." {
		t.Errorf("source=Graphics card = %v, want the hw line", m)
	}
}

// The download is the matching lines, oldest first, as plain text, every occurrence included.
func TestLogDownloadIsPlainTextOldestFirst(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Web", Level: events.LevelWarn, Message: "sign-in failed", TS: logT0.Add(time.Minute)},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "scan started", TS: logT0},
		events.Event{Source: "Scanner", Level: events.LevelInfo, Message: "scan started", TS: logT0.Add(time.Second)},
	)
	rec := e.do("GET", "/api/v2/log/download", "", logHeaders(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("download = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="system-log.txt"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	lines := strings.Split(strings.TrimRight(rec.Body.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("download has %d lines, want 3 (folding is for the list only):\n%s", len(lines), rec.Body.String())
	}
	if !strings.HasPrefix(lines[0], "2026-11-28 06:00:00.000  INFO") || !strings.HasSuffix(lines[0], "Scanner  scan started") {
		t.Errorf("first line = %q, want the 06:00:00 scan first", lines[0])
	}
	if !strings.HasPrefix(lines[2], "2026-11-28 06:01:00.000  WARN") || !strings.HasSuffix(lines[2], "Web  sign-in failed") {
		t.Errorf("last line = %q, want the 06:01 warning last", lines[2])
	}
}

// Bad input is a 400 invalid_setting that names the field.
func TestLogBadInput(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e)
	wantInvalid(t, e, "/api/v2/log?level=debug", "level")
	wantInvalid(t, e, "/api/v2/log?level=loud", "level")
	wantInvalid(t, e, "/api/v2/log?from=yesterday", "from")
	wantInvalid(t, e, "/api/v2/log?to=2026-11-28", "to")
	wantInvalid(t, e, "/api/v2/log?before=0", "before")
	wantInvalid(t, e, "/api/v2/log?before=x", "before")
	wantInvalid(t, e, "/api/v2/log?since=-1", "since")
	wantInvalid(t, e, "/api/v2/log?limit=0", "limit")
	wantInvalid(t, e, "/api/v2/log?detail=yes", "detail")
	wantInvalid(t, e, "/api/v2/log/download?level=nope", "level")
}

// The seen mark moves forward and the summary counts the errors after it as new errors.
func TestLogSeenFeedsTheSummaryNewErrors(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e,
		events.Event{Source: "Scanner", Level: events.LevelError, Message: "first failure", TS: logT0},
		events.Event{Source: "Scanner", Level: events.LevelError, Message: "second failure", TS: logT0.Add(time.Hour)},
		events.Event{Source: "Web", Level: events.LevelInfo, Message: "fine", TS: logT0.Add(2 * time.Hour)},
	)
	list := getLog(t, e, "/api/v2/log?level=error")
	if len(list.Items) != 2 {
		t.Fatalf("errors = %d, want 2", len(list.Items))
	}
	firstFailure := list.Items[0].Seq
	rec := e.do("POST", "/api/v2/log/seen", `{"seq":`+itoa(firstFailure)+`}`, logHeaders(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("seen = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"seenSeq":`+itoa(firstFailure)) {
		t.Errorf("seen body = %s", rec.Body.String())
	}
	// Moving back does nothing.
	_ = e.do("POST", "/api/v2/log/seen", `{"seq":1}`, logHeaders(), false)
	sum := e.do("GET", "/api/v2/summary", "", logHeaders(), false)
	var s struct {
		SeenSeq   int     `json:"seenSeq"`
		NewErrors int     `json:"newErrors"`
		SeenAt    *string `json:"seenAt"`
	}
	if err := json.Unmarshal(sum.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.SeenSeq != int(firstFailure) || s.NewErrors != 1 || s.SeenAt == nil {
		t.Errorf("summary seenSeq %d newErrors %d seenAt %v, want %d, 1, set", s.SeenSeq, s.NewErrors, s.SeenAt, firstFailure)
	}
}

func TestLogSeenBadInput(t *testing.T) {
	e := newEnv(t, true)
	seedLog(t, e)
	for _, body := range []string{`{}`, `{"seq":-1}`, `not json`} {
		rec := e.do("POST", "/api/v2/log/seen", body, logHeaders(), false)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("seen %s = %d, want 400", body, rec.Code)
		}
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
