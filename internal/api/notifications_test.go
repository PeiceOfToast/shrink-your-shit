// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/notify"
)

// roundTripFunc answers a request without a network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// stubTransport answers every request with one status.
func stubTransport(status int) http.RoundTripper {
	return roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})
}

// notification is the page as these tests decode it.
type notification struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	URLShown   string   `json:"urlShown"`
	Enabled    bool     `json:"enabled"`
	Events     []string `json:"events"`
	LastResult *struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		At      string `json:"at"`
	} `json:"lastResult"`
	FailingSince *string `json:"failingSince"`
}

type notificationsPage struct {
	Targets []notification `json:"targets"`
	Summary struct {
		Mode string `json:"mode"`
		At   string `json:"at"`
	} `json:"summary"`
	LinkBase *string `json:"linkBase"`
}

func readNotifications(t *testing.T, e *env, cookie *http.Cookie) (int, notificationsPage, string) {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/notifications", "", withSession(cookie), false)
	body := rec.Body.String()
	var page notificationsPage
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatalf("GET notifications: %v: %s", err, body)
		}
	}
	return rec.Code, page, body
}

// TestNotificationsPageOpensEmptyAtThePageDefaults: a fresh install has no targets, a summary when
// the queue empties at 09:00, and no link address.
func TestNotificationsPageOpensEmptyAtThePageDefaults(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	code, page, body := readNotifications(t, e, cookie)
	if code != http.StatusOK {
		t.Fatalf("GET notifications = %d: %s", code, body)
	}
	if len(page.Targets) != 0 {
		t.Errorf("targets = %+v, want none", page.Targets)
	}
	if page.Summary.Mode != "drained" || page.Summary.At != "09:00" {
		t.Errorf("summary = %+v, want drained 09:00", page.Summary)
	}
	if page.LinkBase != nil {
		t.Errorf("linkBase = %q, want null", *page.LinkBase)
	}
	if !strings.Contains(body, `"targets":[]`) || !strings.Contains(body, `"linkBase":null`) {
		t.Errorf("body = %s, want an empty list and a null link base", body)
	}
}

// TestNotificationsTargetLifecycle: make one, read it masked, change it, and delete it. The address
// never comes back in full.
func TestNotificationsTargetLifecycle(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	created := e.do(http.MethodPost, "/api/v2/notifications/targets",
		mustJSON(t, map[string]any{"kind": "discord", "url": "https://discord.com/api/webhooks/1234/tok3n"}),
		write(withSession(cookie)), false)
	if created.Code != http.StatusCreated {
		t.Fatalf("POST target = %d: %s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), "tok3n") {
		t.Fatalf("the answer holds the address: %s", created.Body.String())
	}
	var target notification
	if err := json.Unmarshal(created.Body.Bytes(), &target); err != nil {
		t.Fatal(err)
	}
	if target.ID != "target-1" || target.Name != "Discord" || target.Kind != "discord" || !target.Enabled {
		t.Errorf("target = %+v, want Discord, enabled, named Discord", target)
	}
	if target.URLShown != "https://discord.com/…" {
		t.Errorf("urlShown = %q, want the host and …", target.URLShown)
	}
	if target.Events == nil || len(target.Events) != 0 {
		t.Errorf("events = %v, want []", target.Events)
	}

	patched := e.do(http.MethodPatch, "/api/v2/notifications/targets/"+target.ID,
		mustJSON(t, map[string]any{"name": "Media", "enabled": false, "events": []string{"job.failed", "job.done"}}),
		write(withSession(cookie)), false)
	if patched.Code != http.StatusOK {
		t.Fatalf("PATCH target = %d: %s", patched.Code, patched.Body.String())
	}
	var changed notification
	if err := json.Unmarshal(patched.Body.Bytes(), &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Name != "Media" || changed.Enabled || len(changed.Events) != 2 || changed.URLShown != target.URLShown {
		t.Errorf("patched target = %+v, want the new fields and the same address", changed)
	}
	cleared := e.do(http.MethodPatch, "/api/v2/notifications/targets/"+target.ID,
		mustJSON(t, map[string]any{"events": []string{}}), write(withSession(cookie)), false)
	var emptied notification
	if err := json.Unmarshal(cleared.Body.Bytes(), &emptied); err != nil {
		t.Fatal(err)
	}
	if emptied.Events == nil || len(emptied.Events) != 0 {
		t.Errorf("events after clearing = %v, want []", emptied.Events)
	}

	deleted := e.do(http.MethodDelete, "/api/v2/notifications/targets/"+target.ID, "", write(withSession(cookie)), false)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d: %s", deleted.Code, deleted.Body.String())
	}
	if _, page, _ := readNotifications(t, e, cookie); len(page.Targets) != 0 {
		t.Errorf("targets after delete = %+v", page.Targets)
	}
	again := e.do(http.MethodDelete, "/api/v2/notifications/targets/"+target.ID, "", write(withSession(cookie)), false)
	if code, message, _ := errorBody(t, again); code != "not_found" || message != "That target doesn't exist any more." {
		t.Errorf("second DELETE = %d %q, want not_found", again.Code, message)
	}
}

// TestNotificationsRefusalsSaveNothing: each bad value is a 400 naming its field and code, and the
// page keeps its earlier settings.
func TestNotificationsRefusalsSaveNothing(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	cases := []struct {
		name   string
		path   string
		body   map[string]any
		code   string
		field  string
		status int
	}{
		{"a kind the page does not offer", "/api/v2/notifications/targets",
			map[string]any{"kind": "smtp", "url": "http://x/y"}, "invalid_kind", "kind", http.StatusBadRequest},
		{"an address with another scheme", "/api/v2/notifications/targets",
			map[string]any{"kind": "webhook", "url": "ftp://x/y"}, "invalid_url", "url", http.StatusBadRequest},
		{"an event the app does not send", "/api/v2/notifications/targets",
			map[string]any{"kind": "webhook", "url": "http://x/y", "events": []string{"job.exploded"}}, "invalid_event", "events", http.StatusBadRequest},
		{"a mode the page does not offer", "/api/v2/notifications",
			map[string]any{"summary": map[string]any{"mode": "hourly", "at": "08:00"}}, "invalid_setting", "summary.mode", http.StatusBadRequest},
		{"a time without its leading zero", "/api/v2/notifications",
			map[string]any{"summary": map[string]any{"mode": "daily", "at": "8:00"}}, "invalid_setting", "summary.at", http.StatusBadRequest},
		{"an address with no scheme", "/api/v2/notifications",
			map[string]any{"linkBase": "nas:8484"}, "invalid_url", "linkBase", http.StatusBadRequest},
	}
	for _, c := range cases {
		method := http.MethodPost
		if c.path == "/api/v2/notifications" {
			method = http.MethodPatch
		}
		rec := e.do(method, c.path, mustJSON(t, c.body), write(withSession(cookie)), false)
		code, _, raw := errorBody(t, rec)
		field, _ := raw["field"].(string)
		if rec.Code != c.status || code != c.code || field != c.field {
			t.Errorf("%s: %d %s field %q, want %d %s on %s", c.name, rec.Code, code, field, c.status, c.code, c.field)
		}
	}
	_, page, _ := readNotifications(t, e, cookie)
	if len(page.Targets) != 0 || page.Summary.Mode != "drained" || page.Summary.At != "09:00" || page.LinkBase != nil {
		t.Errorf("a refusal changed the page: %+v", page)
	}
	missing := e.do(http.MethodPatch, "/api/v2/notifications/targets/nope",
		mustJSON(t, map[string]any{"name": "x"}), write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, missing); missing.Code != http.StatusNotFound || code != "not_found" {
		t.Errorf("PATCH of a missing target = %d %s", missing.Code, code)
	}
}

// TestNotificationsSaveTheSummaryAndTheAddress: each is saved only when the body has it, and a null
// link base clears it.
func TestNotificationsSaveTheSummaryAndTheAddress(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	patched := e.do(http.MethodPatch, "/api/v2/notifications",
		mustJSON(t, map[string]any{"summary": map[string]any{"mode": "weekly", "at": "18:30"}}),
		write(withSession(cookie)), false)
	if patched.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", patched.Code, patched.Body.String())
	}
	var page notificationsPage
	if err := json.Unmarshal(patched.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Summary.Mode != "weekly" || page.Summary.At != "18:30" || page.LinkBase != nil {
		t.Errorf("after the summary: %+v", page)
	}
	base := e.do(http.MethodPatch, "/api/v2/notifications", mustJSON(t, map[string]any{"linkBase": "http://nas:8484"}),
		write(withSession(cookie)), false)
	if err := json.Unmarshal(base.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.LinkBase == nil || *page.LinkBase != "http://nas:8484" || page.Summary.Mode != "weekly" {
		t.Errorf("after the link base: %+v", page)
	}
	clear := e.do(http.MethodPatch, "/api/v2/notifications", mustJSON(t, map[string]any{"linkBase": nil}),
		write(withSession(cookie)), false)
	if err := json.Unmarshal(clear.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.LinkBase != nil || page.Summary.At != "18:30" {
		t.Errorf("after clearing the link base: %+v", page)
	}
	// Off reads no time, so an unused one does not block it: the page hides that field for Off.
	off := e.do(http.MethodPatch, "/api/v2/notifications",
		mustJSON(t, map[string]any{"summary": map[string]any{"mode": "off", "at": "8:00"}}),
		write(withSession(cookie)), false)
	if off.Code != http.StatusOK {
		t.Fatalf("PATCH off = %d: %s", off.Code, off.Body.String())
	}
	if err := json.Unmarshal(off.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Summary.Mode != "off" || page.Summary.At != "8:00" {
		t.Errorf("after Off: %+v", page.Summary)
	}
}

// TestNotificationTestReachesTheAddressAndIsRecorded: a test of a saved target posts to its address
// and becomes its lastResult; an edited address is tried without being saved; a bad one is refused
// before anything is sent.
func TestNotificationTestReachesTheAddressAndIsRecorded(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	var hits atomic.Int32
	var contents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(raw, &body)
		contents = append(contents, body.Content)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	e.notifySender = &notify.Sender{Client: srv.Client(), Waits: []time.Duration{0}}
	e.srv.Ready(e.deps())

	created := e.do(http.MethodPost, "/api/v2/notifications/targets",
		mustJSON(t, map[string]any{"kind": "discord", "url": srv.URL + "/api/webhooks/1/tok3n"}),
		write(withSession(cookie)), false)
	if created.Code != http.StatusCreated {
		t.Fatalf("POST target = %d: %s", created.Code, created.Body.String())
	}
	tested := e.do(http.MethodPost, "/api/v2/notifications/test",
		mustJSON(t, map[string]any{"id": "target-1"}), write(withSession(cookie)), false)
	if tested.Code != http.StatusOK {
		t.Fatalf("POST test = %d: %s", tested.Code, tested.Body.String())
	}
	var answer struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(tested.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.OK || answer.Message != "Sent. Discord answered 204." {
		t.Errorf("test answer = %+v", answer)
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests, want one", hits.Load())
	}
	if len(contents) != 1 || !strings.Contains(contents[0], "This is a test message.") {
		t.Errorf("content = %q, want the test sentence", contents)
	}
	_, page, _ := readNotifications(t, e, cookie)
	if len(page.Targets) != 1 || page.Targets[0].LastResult == nil || !page.Targets[0].LastResult.OK {
		t.Fatalf("the test was not recorded: %+v", page.Targets)
	}
	if page.Targets[0].LastResult.At != "2026-11-27T04:00:00.000Z" {
		t.Errorf("lastResult.at = %q, want the env's clock", page.Targets[0].LastResult.At)
	}
	// An edited address is tried without being saved: the saved target's address does not change.
	edited := e.do(http.MethodPost, "/api/v2/notifications/test",
		mustJSON(t, map[string]any{"id": "target-1", "url": "ftp://wrong"}), write(withSession(cookie)), false)
	if code, _, _ := errorBody(t, edited); edited.Code != http.StatusBadRequest || code != "invalid_url" {
		t.Errorf("test of an edited bad address = %d %s", edited.Code, code)
	}
	if hits.Load() != 1 {
		t.Errorf("a refused address sent %d requests", hits.Load())
	}
	missing := e.do(http.MethodPost, "/api/v2/notifications/test",
		mustJSON(t, map[string]any{"id": "nope"}), write(withSession(cookie)), false)
	if missing.Code != http.StatusNotFound {
		t.Errorf("test of a missing target = %d", missing.Code)
	}
	// A target that refuses the message is a 200 with ok:false: the address answered, and that is
	// the answer.
	e.notifySender = &notify.Sender{Client: &http.Client{Transport: stubTransport(http.StatusUnauthorized)}, Waits: []time.Duration{0}}
	e.srv.Ready(e.deps())
	refused := e.do(http.MethodPost, "/api/v2/notifications/test",
		mustJSON(t, map[string]any{"id": "target-1"}), write(withSession(cookie)), false)
	if refused.Code != http.StatusOK {
		t.Fatalf("a refused send = %d, want 200", refused.Code)
	}
	if err := json.Unmarshal(refused.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.OK || answer.Message != "Discord answered 401: the webhook URL is wrong or was deleted." {
		t.Errorf("refused answer = %+v", answer)
	}
}

// TestNotifyEventsIsThePagesList: the events route answers the four codes that fire today, with
// their names — the page must not offer a subscription that never sends.
func TestNotifyEventsIsThePageList(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	rec := e.do(http.MethodGet, "/api/v2/notifications/events", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET events = %d: %s", rec.Code, rec.Body.String())
	}
	var events []struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	want := []struct{ code, name string }{
		{"job.failed", "A job failed"},
		{"job.done", "A job finished"},
		{"share.down", "A share dropped"},
		{"health.failed", "A health check failed"},
		{"batch.finished", "A summary of finished jobs"},
	}
	if len(events) != len(want) {
		t.Fatalf("%d events, want %d: %+v", len(events), len(want), events)
	}
	for i, w := range want {
		if events[i].Code != w.code || events[i].Name != w.name {
			t.Errorf("event %d = %+v, want %s %q", i, events[i], w.code, w.name)
		}
	}
	if strings.Contains(rec.Body.String(), "delivered") {
		t.Errorf("the answer carries a delivered flag: %s", rec.Body.String())
	}
}
