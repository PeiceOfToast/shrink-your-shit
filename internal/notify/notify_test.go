// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// xorSealer is a reversible stand-in for secret.key's sealer: these tests care that the store seals
// the address (and that the plain one is not in the row), not that GCM works. internal/system's own
// test covers the real one.
type xorSealer struct{}

func (xorSealer) Seal(plain []byte) ([]byte, error) {
	out := append([]byte{0x7e}, plain...)
	for i := 1; i < len(out); i++ {
		out[i] ^= 0x5a
	}
	return out, nil
}

func (xorSealer) Unseal(sealed []byte) ([]byte, error) {
	if len(sealed) == 0 || sealed[0] != 0x7e {
		return nil, errors.New("not a sealed value")
	}
	out := append([]byte(nil), sealed[1:]...)
	for i := range out {
		out[i] ^= 0x5a
	}
	return out, nil
}

var testNow = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

// newStore is a migrated database with the fake sealer and a hand clock.
func newStore(t *testing.T) (*Store, *store.DB) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	s := Open(db, xorSealer{})
	s.Now = func() time.Time { return testNow }
	return s, db
}

func create(t *testing.T, s *Store, in NewTarget) Target {
	t.Helper()
	if in.Enabled == nil {
		enabled := true
		in.Enabled = &enabled
	}
	target, err := s.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("Create(%+v): %v", in, err)
	}
	return target
}

// TestCreateReadsTheTargetBackMasked: the page sees the address with everything after the host
// hidden; the row holds it sealed and nothing else holds it in the clear.
func TestCreateReadsTheTargetBackMasked(t *testing.T) {
	s, db := newStore(t)
	target := create(t, s, NewTarget{Kind: KindWebhook, URL: "http://10.0.2.9:8123/hook/tok3n"})
	if target.URL != "http://10.0.2.9:8123/…" {
		t.Errorf("urlShown = %q, want the host and …", target.URL)
	}
	if target.Name != "Webhook" || !target.Enabled || target.LastResult != nil || target.FailingSince != nil {
		t.Errorf("target = %+v, want the page's opening shape", target)
	}
	if target.Events == nil || len(target.Events) != 0 {
		t.Errorf("events = %v, want an empty list, not nil", target.Events)
	}
	var sealed []byte
	if err := db.Read().QueryRow(`SELECT url_sealed FROM notify_targets WHERE id = ?`, target.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "tok3n") {
		t.Fatal("the address is in the row in the clear")
	}
	plain, err := xorSealer{}.Unseal(sealed)
	if err != nil || string(plain) != "http://10.0.2.9:8123/hook/tok3n" {
		t.Errorf("sealed row opens to %q (%v), want the address", plain, err)
	}
}

// TestCreateRefusesWhatThePageCannotUse: each check names its field and code.
func TestCreateRefusesWhatThePageCannotUse(t *testing.T) {
	s, _ := newStore(t)
	for _, c := range []struct {
		name      string
		kind, url string
		events    []string
		code, fld string
	}{
		{"a kind the page does not offer", "smtp", "http://x/y", nil, "invalid_kind", "kind"},
		{"an address with another scheme", KindWebhook, "ftp://x/y", nil, "invalid_url", "url"},
		{"an address with no scheme", KindWebhook, "10.0.2.9/hook", nil, "invalid_url", "url"},
		{"an address with no host", KindWebhook, "http:///hook", nil, "invalid_url", "url"},
		{"an event the app does not send", KindWebhook, "http://x/y", []string{"job.exploded"}, "invalid_event", "events"},
	} {
		_, err := s.Create(context.Background(), NewTarget{Kind: c.kind, URL: c.url, Events: c.events})
		r, ok := AsRefusal(err)
		if !ok || r.Code != c.code || r.Field != c.fld {
			t.Errorf("%s: err = %v, want %s on %s", c.name, err, c.code, c.fld)
		}
	}
	if targets, _ := s.List(context.Background()); len(targets) != 0 {
		t.Errorf("a refused create saved %d targets", len(targets))
	}
}

// TestPatchChangesOnlyWhatTheBodyHas: omitting the address keeps the saved one; giving it seals the
// new one. A patch of a target that is not there is ErrNotFound.
func TestPatchChangesOnlyWhatTheBodyHas(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	target := create(t, s, NewTarget{Kind: KindDiscord, URL: "https://discord.com/api/webhooks/one/aaa"})
	name, events, enabled := "Media", []string{"job.failed"}, false
	got, err := s.Patch(ctx, target.ID, Patch{Name: &name, Events: events, Enabled: &enabled})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Media" || got.Enabled || len(got.Events) != 1 || got.Events[0] != "job.failed" {
		t.Errorf("patched target = %+v", got)
	}
	if got.URL != target.URL {
		t.Errorf("urlShown changed to %q without a new address", got.URL)
	}
	if kind, address, err := s.Address(ctx, target.ID); err != nil || kind != KindDiscord || address != "https://discord.com/api/webhooks/one/aaa" {
		t.Errorf("the saved address is %q (%v), want the one it was made with", address, err)
	}
	url := "https://discord.com/api/webhooks/two/bbb"
	if _, err := s.Patch(ctx, target.ID, Patch{URL: &url}); err != nil {
		t.Fatal(err)
	}
	if _, address, _ := s.Address(ctx, target.ID); address != url {
		t.Errorf("after the patch the address is %q, want the new one", address)
	}
	if _, err := s.Patch(ctx, "nope", Patch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("patch of a missing target = %v, want ErrNotFound", err)
	}
}

// TestDeleteRemovesTheTargetOnce: a second delete is ErrNotFound, as is reading it.
func TestDeleteRemovesTheTargetOnce(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	target := create(t, s, NewTarget{Kind: KindWebhook, URL: "http://x/y"})
	if err := s.Delete(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, target.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, target.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete = %v, want ErrNotFound", err)
	}
}

// TestSettingsOpenAtThePageDefaultsAndRoundTrip: drained 09:00 with no address; then what is saved
// reads back, and a cleared address sends names only.
func TestSettingsOpenAtThePageDefaults(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	summary, link, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary != DefaultSummary || summary.Mode != "drained" || summary.At != "09:00" {
		t.Errorf("summary = %+v, want drained 09:00", summary)
	}
	if link != nil {
		t.Errorf("linkBase = %q, want nil", *link)
	}
	daily := Summary{Mode: "daily", At: "08:00"}
	base := "http://nas:8484/"
	summary, link, err = s.SaveSettings(ctx, &daily, &base, true)
	if err != nil {
		t.Fatal(err)
	}
	if summary != daily || link == nil || *link != base {
		t.Errorf("saved summary = %+v link = %v", summary, link)
	}
	if _, link, err = s.SaveSettings(ctx, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if link != nil {
		t.Errorf("after clearing, linkBase = %q, want nil", *link)
	}
}

// TestSettingsRefuseBadValuesAndSaveNothing: a refused change leaves the stored one alone.
func TestSettingsRefuseBadValuesAndSaveNothing(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	daily := Summary{Mode: "daily", At: "08:00"}
	base := "http://nas:8484"
	if _, _, err := s.SaveSettings(ctx, &daily, &base, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		summary   *Summary
		link      *string
		setLink   bool
		code, fld string
	}{
		{"a mode the page does not offer", &Summary{Mode: "hourly", At: "08:00"}, nil, false, "invalid_setting", "summary.mode"},
		{"a time without its leading zero", &Summary{Mode: "daily", At: "8:00"}, nil, false, "invalid_setting", "summary.at"},
		{"an hour past the day", &Summary{Mode: "daily", At: "24:00"}, nil, false, "invalid_setting", "summary.at"},
		{"an address with no scheme", nil, ptr("nas:8484"), true, "invalid_url", "linkBase"},
	} {
		_, _, err := s.SaveSettings(ctx, c.summary, c.link, c.setLink)
		r, ok := AsRefusal(err)
		if !ok || r.Code != c.code || r.Field != c.fld {
			t.Errorf("%s: err = %v, want %s on %s", c.name, err, c.code, c.fld)
		}
		summary, link, err := s.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if summary != daily || link == nil || *link != base {
			t.Errorf("%s: stored settings are %+v %v, want the earlier ones", c.name, summary, link)
		}
	}
	// A time only daily and weekly read does not block Off: the page hides the field, and the person's
	// choice stands.
	if summary, _, err := s.SaveSettings(ctx, &Summary{Mode: "off", At: "8:00"}, nil, false); err != nil {
		t.Errorf("Off with an unused time = %v, want it saved", err)
	} else if summary.Mode != "off" || summary.At != "8:00" {
		t.Errorf("Off with an unused time saved as %+v", summary)
	}
}

func ptr[T any](v T) *T { return &v }

// TestFailingSinceIsTheFirstOfThreeInARow: the page calls a target failing after three failed sends,
// dated from the first, and a success clears it.
func TestFailingSinceIsTheFirstOfThreeInARow(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	target := create(t, s, NewTarget{Kind: KindWebhook, URL: "http://x/y"})
	at := func(min int) time.Time { return testNow.Add(time.Duration(min) * time.Minute) }
	// Two failures are not failing yet.
	for _, min := range []int{0, 5} {
		s.Now = func() time.Time { return at(min) }
		if err := s.RecordTest(ctx, target.ID, false, "Didn't answer. Check the address."); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Get(ctx, target.ID); got.FailingSince != nil {
		t.Fatalf("failingSince after two failures = %v, want nil", *got.FailingSince)
	}
	s.Now = func() time.Time { return at(10) }
	if err := s.RecordTest(ctx, target.ID, false, "Didn't answer. Check the address."); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, target.ID)
	if got.FailingSince == nil || !got.FailingSince.Equal(at(0)) {
		t.Fatalf("failingSince = %v, want the first failure's time %v", got.FailingSince, at(0))
	}
	if got.LastResult == nil || got.LastResult.OK || got.LastResult.Message != "Didn't answer. Check the address." || !got.LastResult.At.Equal(at(10)) {
		t.Errorf("lastResult = %+v", got.LastResult)
	}
	// A success clears the streak.
	s.Now = func() time.Time { return at(15) }
	if err := s.RecordTest(ctx, target.ID, true, "Message delivered."); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, target.ID); got.FailingSince != nil {
		t.Errorf("failingSince after a success = %v, want nil", *got.FailingSince)
	}
}

// TestNoSecretIsInThePage: the whole page's JSON holds no part of an address that makes a webhook
// work, whether the send last succeeded or failed.
func TestNoSecretIsInThePage(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	target := create(t, s, NewTarget{Kind: KindDiscord, URL: "https://discord.com/api/webhooks/1234/tok3n"})
	if err := s.RecordTest(ctx, target.ID, false, "Discord answered 401: the webhook URL is wrong or was deleted."); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "tok3n") || strings.Contains(string(raw), "/api/webhooks/1234") {
		t.Fatalf("the page holds the address: %s", raw)
	}
}

// TestShippedMigration17CreatesTheTargetsTable: a database that shipped at 16 keeps its schema and
// gains the targets table at 17; a second migrate (a restart) does not fail.
func TestShippedMigration17CreatesTheTargetsTable(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The database shipped at 16: schema 16 was in place, and this build's migration 17 is pending.
	if err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("PRAGMA user_version = 16")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatalf("upgrading a schema-16 database: %v", err)
	}
	for _, col := range []string{"id", "name", "kind", "url_sealed", "enabled", "events", "failing_since"} {
		var n int
		if err := db.Read().QueryRow(`SELECT COUNT(*) FROM pragma_table_info('notify_targets') WHERE name = ?`, col).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("notify_targets.%s present %d times, want once", col, n)
		}
	}
	if err := db.Migrate(); err != nil {
		t.Errorf("a second Migrate failed: %v", err)
	}
}

// ---- sending

// recording is one POST a fake target received.
type recording struct {
	path string
	body webhookBody
	raw  []byte
}

// fakeTarget answers each request with the next status, recording what it got.
type fakeTarget struct {
	mu       sync.Mutex
	statuses []int
	got      []recording
}

func (f *fakeTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	var body webhookBody
	_ = json.Unmarshal(raw, &body)
	f.got = append(f.got, recording{path: r.URL.Path, body: body, raw: raw})
	status := http.StatusNoContent
	if len(f.statuses) > 0 {
		status = f.statuses[0]
		f.statuses = f.statuses[1:]
	}
	w.WriteHeader(status)
}

func (f *fakeTarget) requests() []recording {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recording(nil), f.got...)
}

// senderFor is a sender with no waits between tries, reaching target.
func senderFor(target *fakeTarget) (*Sender, *httptest.Server) {
	srv := httptest.NewServer(target)
	return &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}}, srv
}

// TestSendPostsWhatHappenedAndRetriesAPassingFailure: a 500 is tried again, and the body is the
// event, its name, the sentence, when and the link.
func TestSendPostsWhatHappenedAndRetriesAPassingFailure(t *testing.T) {
	target := &fakeTarget{statuses: []int{http.StatusInternalServerError, http.StatusBadGateway}}
	sender, srv := senderFor(target)
	defer srv.Close()
	msg := Message{Code: "job.failed", Name: "A job failed", Text: "The job failed: no space for the preview.",
		At: testNow, Link: "http://nas:8484/jobs/7"}
	ok, said := sender.Send(context.Background(), KindWebhook, srv.URL+"/hook/tok3n", msg)
	if !ok || said != "Sent. The webhook answered 204." {
		t.Fatalf("Send = %v %q, want a delivery after two failures", ok, said)
	}
	got := target.requests()
	if len(got) != 3 {
		t.Fatalf("%d requests, want 3 (two failures, then the one that worked)", len(got))
	}
	last := got[2]
	if last.path != "/hook/tok3n" {
		t.Errorf("path = %q", last.path)
	}
	if last.body.Event != "job.failed" || last.body.Name != "A job failed" || last.body.Message != msg.Text ||
		!last.body.At.Equal(testNow) || last.body.Link != "http://nas:8484/jobs/7" {
		t.Errorf("body = %+v", last.body)
	}
}

// TestSendDiscordUsesItsOwnShapeAndDoesNotRetryAWrongWebhook: Discord gets {content}; its 401 means
// the address itself is wrong, so asking again cannot help.
func TestSendDiscordUsesItsOwnShapeAndDoesNotRetryAWrongWebhook(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body discordBody
		_ = json.Unmarshal(raw, &body)
		got = append(got, body.Content)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	sender := &Sender{Client: srv.Client(), Waits: []time.Duration{0, 0}}
	ok, said := sender.Send(context.Background(), KindDiscord, srv.URL+"/api/webhooks/1/tok3n",
		Message{Code: "share.down", Name: "A share dropped", Text: "The share for Movies dropped.", At: testNow, Link: "http://nas:8484/settings/shares"})
	if ok {
		t.Fatal("a 401 was reported as sent")
	}
	if said != "Discord answered 401: the webhook URL is wrong or was deleted." {
		t.Errorf("said = %q", said)
	}
	if len(got) != 1 {
		t.Errorf("%d requests, want 1: a wrong webhook is not retried", len(got))
	}
	if len(got) == 1 && got[0] != "A share dropped — The share for Movies dropped.\nhttp://nas:8484/settings/shares" {
		t.Errorf("content = %q", got[0])
	}
}

// TestSendWithNoAnswerSaysSo: nothing listening is the page's "Didn't answer" sentence, and the
// sentence holds no part of the address.
func TestSendWithNoAnswerSaysSo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	address := srv.URL + "/hook/tok3n"
	srv.Close()
	sender := &Sender{Waits: []time.Duration{0, 0}}
	ok, said := sender.Send(context.Background(), KindWebhook, address, Message{Code: "job.done", Name: "A job finished", Text: "Done.", At: testNow})
	if ok || said != "Didn't answer. Check the address." {
		t.Fatalf("Send = %v %q, want the no-answer sentence", ok, said)
	}
	if strings.Contains(said, "tok3n") || strings.Contains(said, srv.URL) {
		t.Errorf("the sentence holds the address: %q", said)
	}
}

// TestEventsListOnlyWhatCanBeSent: the page offers exactly the codes EventCode can produce plus the
// summary's own, so a subscription never points at something that cannot fire; and every bus code
// round-trips.
func TestEventsListOnlyWhatCanBeSent(t *testing.T) {
	probes := map[string]events.Event{
		"job.failed":    {Kind: events.KindFailed},
		"job.done":      {Kind: events.KindDone},
		"share.down":    {Kind: events.KindShareDown},
		"health.failed": {Kind: events.KindWarning, Code: "health.failed"},
	}
	// batch.done is the one code with a sender of its own: the summary, not the bus.
	if want := len(probes) + 1; len(Events) != want {
		t.Fatalf("Events lists %d codes, want %d (the four the bus carries and the summary)", len(Events), want)
	}
	seen := map[string]bool{}
	for _, e := range Events {
		if e.Code == "batch.done" {
			seen[e.Code] = true // the summary sends it, not the bus
			continue
		}
		probe, hasSignal := probes[e.Code]
		if !hasSignal {
			t.Errorf("%s is offered but the bus has no signal for it", e.Code)
			continue
		}
		if code, ok := EventCode(probe); !ok || code != e.Code {
			t.Errorf("%s: EventCode says %q %v", e.Code, code, ok)
		}
		seen[e.Code] = true
	}
	for code := range probes {
		if !seen[code] {
			t.Errorf("%s has a signal but is not offered", code)
		}
	}
}

// TestEventCodeIsTheFourTheBusCarries: only these four bus events are notifiable today.
func TestEventCodeIsTheFourTheBusCarries(t *testing.T) {
	for _, c := range []struct {
		ev   events.Event
		code string
		ok   bool
	}{
		{events.Event{Kind: events.KindFailed}, "job.failed", true},
		{events.Event{Kind: events.KindDone}, "job.done", true},
		{events.Event{Kind: events.KindShareDown}, "share.down", true},
		{events.Event{Kind: events.KindWarning, Code: "health.failed"}, "health.failed", true},
		{events.Event{Kind: events.KindWarning, Code: "replace.attention"}, "", false},
		{events.Event{Kind: events.KindDone, Code: "health.failed"}, "health.failed", true},
	} {
		code, ok := EventCode(c.ev)
		if code != c.code || ok != c.ok {
			t.Errorf("%+v = %q %v, want %q %v", c.ev, code, ok, c.code, c.ok)
		}
	}
}

// ---- delivery

// safeLog is a log a test can read while the deliverer's goroutines still write it.
type safeLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *safeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *safeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// deliveryEnv is a store whose bus reaches one deliverer over fake targets.
type deliveryEnv struct {
	store  *Store
	bus    *events.Bus
	target *fakeTarget
	srv    *httptest.Server
	log    *safeLog
}

func newDeliveryEnv(t *testing.T) *deliveryEnv { return newDeliveryEnvBuffer(t, 0) }

// newDeliveryEnvBuffer is newDeliveryEnv with the bus's subscriber buffer set; zero is the bus default.
func newDeliveryEnvBuffer(t *testing.T, subscriberBuffer int) *deliveryEnv {
	t.Helper()
	s, _ := newStore(t)
	target := &fakeTarget{}
	srv := httptest.NewServer(target)
	t.Cleanup(srv.Close)
	bus, err := events.New(events.Options{Clock: func() time.Time { return testNow }, Stderr: io.Discard, SubscriberBuffer: subscriberBuffer})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close(context.Background()) })
	return &deliveryEnv{store: s, bus: bus, target: target, srv: srv, log: &safeLog{}}
}

func (e *deliveryEnv) deliverer() *Deliverer {
	return &Deliverer{
		Store: e.store, Bus: e.bus, Stderr: e.log,
		Sender: &Sender{Client: e.srv.Client(), Waits: []time.Duration{0, 0}},
	}
}

// startDelivery runs d until the test ends, then stops it and waits for Run to return before the store's
// temp folder is removed: a sender goroutine that outlived its test wrote into a folder being torn down.
func startDelivery(t *testing.T, d *Deliverer, ctx context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the deliverer did not stop before the test ended")
		}
	})
}

// runSubscribed starts d and waits until its reader has a subscription, so a test's burst cannot land
// before anything is listening (which would test nothing and pass on a deliverer that cannot resubscribe).
func runSubscribed(t *testing.T, d *Deliverer, ctx context.Context) {
	t.Helper()
	subscribed := make(chan struct{}, 1)
	d.Subscribed = func() {
		select {
		case subscribed <- struct{}{}:
		default:
		}
	}
	startDelivery(t, d, ctx)
	select {
	case <-subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("the deliverer never subscribed to the bus")
	}
}

// eventually polls until cond holds, or fails the test after a few seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestDeliveryGoesToTheTargetsThatListTheEvent: one event reaches the enabled target that asked for
// it, with the link the app's address makes, and leaves the others alone.
func TestDeliveryGoesToTheTargetsThatListTheEvent(t *testing.T) {
	e := newDeliveryEnv(t)
	ctx := context.Background()
	base := e.srv.URL
	if _, _, err := e.store.SaveSettings(ctx, nil, &base, true); err != nil {
		t.Fatal(err)
	}
	wanted := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/wanted", Events: []string{"job.failed"}})
	other := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/other", Events: []string{"job.done"}})
	off := false
	disarmed := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/off", Events: []string{"job.failed"}, Enabled: &off})

	startDelivery(t, e.deliverer(), ctx)
	ev := events.Event{Kind: events.KindFailed, JobID: 7, Level: events.LevelError, Message: "The job failed: no space for the preview.", TS: testNow}
	eventually(t, "the failure to reach its target", func() bool {
		_ = e.bus.Emit(ev)
		got, err := e.store.Get(ctx, wanted.ID)
		return err == nil && got.LastResult != nil
	})
	requests := e.target.requests()
	if len(requests) == 0 {
		t.Fatal("the event reached no target")
	}
	if requests[0].path != "/hook/wanted" {
		t.Fatalf("first request went to %q, want the target that lists job.failed", requests[0].path)
	}
	body := requests[0].body
	if body.Event != "job.failed" || body.Name != "A job failed" || body.Message != ev.Message || body.Link != e.srv.URL+"/jobs/7" {
		t.Errorf("body = %+v", body)
	}
	if got, _ := e.store.Get(ctx, other.ID); got.LastResult != nil {
		t.Errorf("the target that lists only job.done got %+v", got.LastResult)
	}
	if got, _ := e.store.Get(ctx, disarmed.ID); got.LastResult != nil {
		t.Errorf("a disabled target got %+v", got.LastResult)
	}
	for _, r := range requests[1:] {
		if r.path != "/hook/wanted" {
			t.Errorf("event reached %s too", r.path)
		}
	}
}

// TestDeliveryIsOneEventPerSubscriptionAndAFailureIsRecorded: a target that answers 500 gets its
// failure recorded with the page's sentence, and the log line names the target, never the address.
func TestDeliveryIsOneEventPerSubscriptionAndAFailureIsRecorded(t *testing.T) {
	e := newDeliveryEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// Every try fails: 500 is worth retrying, so a short list would be a success on a later event.
	e.target.statuses = []int{
		http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError,
		http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError,
		http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError,
	}
	e.store.Now = func() time.Time { return testNow }
	target := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/tok3n", Events: []string{"job.failed"}})
	runSubscribed(t, e.deliverer(), ctx)
	// One event, emitted once: a poll that re-emits would enqueue more sends, and three failed sends in a
	// row set failingSince.
	if err := e.bus.Emit(events.Event{Kind: events.KindFailed, JobID: 3, Level: events.LevelError, Message: "It failed.", TS: testNow}); err != nil {
		t.Fatal(err)
	}
	var got Target
	eventually(t, "the failure to be recorded", func() bool {
		var err error
		got, err = e.store.Get(ctx, target.ID)
		return err == nil && got.LastResult != nil
	})
	if got.LastResult.OK || got.LastResult.Message != "The webhook answered 500." {
		t.Fatalf("lastResult = %+v, want the 500 sentence", got.LastResult)
	}
	if got.FailingSince != nil {
		t.Errorf("one failure set failingSince = %v", *got.FailingSince)
	}
	eventually(t, "the failure in the log", func() bool {
		said := e.log.String()
		return strings.Contains(said, target.ID) && strings.Contains(said, "job.failed")
	})
	said := e.log.String()
	if strings.Contains(said, "tok3n") || strings.Contains(said, e.srv.URL) {
		t.Errorf("the log holds the address: %q", said)
	}
}

// TestDeliveryOfAnEventTheAppDoesNotSendIsSilent: a warning that is not health.failed sends nothing
// even to a target that lists health.failed.
func TestDeliveryOfAnEventTheAppDoesNotSendIsSilent(t *testing.T) {
	e := newDeliveryEnv(t)
	ctx := context.Background()
	target := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/x", Events: []string{"health.failed"}})
	r := &runner{d: e.deliverer(), queues: map[string]*targetQueue{}}
	r.deliver(ctx, events.Event{Kind: events.KindWarning, Code: "replace.attention", Message: "Originais need a look.", TS: testNow})
	if got, _ := e.store.Get(ctx, target.ID); got.LastResult != nil {
		t.Errorf("an unrelated warning reached the target: %+v", got.LastResult)
	}
	if n := len(e.target.requests()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// TestDeliverySurvivesABurstWithAHungTarget: a target that never answers fills its own small queue and
// drops its own waiting messages; the bus subscriber is replaced when the bus drops it, so the healthy
// target still gets a later event and Run is still alive. With the send on the read path the burst
// pushes the subscriber off the bus, Run returns, and every later notification is lost.
func TestDeliverySurvivesABurstWithAHungTarget(t *testing.T) {
	e := newDeliveryEnv(t)
	hang := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Never answers: the test ends by closing hang, ahead of the server closing.
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(hung.Close)
	t.Cleanup(func() { close(hang) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/ok", Events: []string{"job.failed"}})
	stuck := create(t, e.store, NewTarget{Kind: KindWebhook, URL: hung.URL + "/hook/stuck", Events: []string{"job.failed"}})
	runSubscribed(t, e.deliverer(), ctx)

	// Larger than the bus's subscriber buffer (256), emitted without a pause: the bus drops a reader
	// that falls behind, and only a fresh subscription keeps delivery going.
	for i := 0; i < 600; i++ {
		if err := e.bus.Emit(events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: fmt.Sprintf("burst %d", i), TS: testNow}); err != nil {
			t.Fatalf("emit %d: %v", i, err)
		}
	}
	// A trickle the reader can keep up with then fills the stuck target's own queue: it must drop its
	// oldest waiting messages and say so, without holding the healthy target.
	eventually(t, "the stuck target to say messages were dropped", func() bool {
		_ = e.bus.Emit(events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: "more", TS: testNow})
		time.Sleep(time.Millisecond)
		got, err := e.store.Get(ctx, stuck.ID)
		return err == nil && got.LastResult != nil && got.LastResult.Message == droppedSentence
	})

	after := events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: "after the burst", TS: testNow}
	eventually(t, "the later event to reach the healthy target", func() bool {
		_ = e.bus.Emit(after)
		for _, r := range e.target.requests() {
			if r.body.Message == "after the burst" {
				return true
			}
		}
		return false
	})
	// Run is still reading the bus: one more event reaches the healthy target too.
	again := events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: "still alive", TS: testNow}
	eventually(t, "a second later event to reach the healthy target", func() bool {
		_ = e.bus.Emit(again)
		for _, r := range e.target.requests() {
			if r.body.Message == "still alive" {
				return true
			}
		}
		return false
	})
}

// TestDeliveryResubscribesWhenTheBusDropsIt: the bus closes a subscriber that falls behind. Run takes a
// fresh subscription, says once that events were missed, and an event sent afterwards still reaches its
// target. Without that, one flood ends delivery until a restart.
func TestDeliveryResubscribesWhenTheBusDropsIt(t *testing.T) {
	// A subscriber buffer of one guarantees the flood below is dropped.
	e := newDeliveryEnvBuffer(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/ok", Events: []string{"job.failed"}})
	// Wait for Run's subscription before flooding: events sent before it are not the bus's drop.
	runSubscribed(t, e.deliverer(), ctx)
	for i := 0; i < 500; i++ {
		_ = e.bus.Emit(events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: fmt.Sprintf("flood %d", i), TS: testNow})
	}
	later := events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: "after the drop", TS: testNow}
	eventually(t, "an event after the drop to reach the target", func() bool {
		_ = e.bus.Emit(later)
		for _, r := range e.target.requests() {
			if r.body.Message == "after the drop" {
				return true
			}
		}
		return false
	})
	if n := strings.Count(e.log.String(), "fell behind"); n != 1 {
		t.Errorf("the log says %d times that the subscriber was dropped, want once: %q", n, e.log.String())
	}
}

// TestDeliveryWritesNothingAfterTheRunIsCancelled: a send that finishes as the app stops writes nothing and
// says nothing, so no goroutine touches the store after teardown, not even a line about a failed write.
func TestDeliveryWritesNothingAfterTheRunIsCancelled(t *testing.T) {
	e := newDeliveryEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	target := create(t, e.store, NewTarget{Kind: KindWebhook, URL: e.srv.URL + "/hook/stopping", Events: []string{"job.failed"}})
	cancel()
	r := &runner{d: e.deliverer(), queues: map[string]*targetQueue{}}
	q := &targetQueue{ch: make(chan outbox, 1)}
	r.sendOne(ctx, target.ID, q, outbox{kind: KindWebhook, address: e.srv.URL, msg: Message{Code: "job.failed", Name: "A job failed"}})
	got, err := e.store.Get(context.Background(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastResult != nil {
		t.Errorf("a cancelled run recorded %+v", got.LastResult)
	}
	if said := e.log.String(); strings.Contains(said, "record the send") {
		t.Errorf("a cancelled run tried to record: %q", said)
	}
}

// TestDeliveryStopsWhenTheBusCloses: with the app's context still live, a bus that closes ends Run instead
// of resubscribing to a dead bus for as long as the app runs.
func TestDeliveryStopsWhenTheBusCloses(t *testing.T) {
	e := newDeliveryEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := e.deliverer()
	subscribed := make(chan struct{}, 1)
	d.Subscribed = func() {
		select {
		case subscribed <- struct{}{}:
		default:
		}
	}
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	select {
	case <-subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("the deliverer never subscribed to the bus")
	}
	if err := e.bus.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the bus closed")
	}
}

// TestDeliveryRunStopsWhenCancelled: main cancels the deliverer and waits for Run to return before the
// store closes, so a stop must end a send that is already waiting on a target, not just the bus read.
func TestDeliveryRunStopsWhenCancelled(t *testing.T) {
	e := newDeliveryEnv(t)
	// A target that holds the request open until the stopping test lets it go.
	holding := make(chan struct{}, 1)
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case holding <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(hung.Close)
	t.Cleanup(func() { close(release) })
	create(t, e.store, NewTarget{Kind: KindWebhook, URL: hung.URL + "/hook", Events: []string{"job.failed"}})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := e.deliverer()
	d.Sender.Client = hung.Client()
	subscribed := make(chan struct{}, 1)
	d.Subscribed = func() {
		select {
		case subscribed <- struct{}{}:
		default:
		}
	}
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	select {
	case <-subscribed:
	case <-time.After(5 * time.Second):
		t.Fatal("the deliverer never subscribed to the bus")
	}
	_ = e.bus.Emit(events.Event{Kind: events.KindFailed, Level: events.LevelError, Message: "held", TS: testNow})
	select {
	case <-holding:
	case <-time.After(5 * time.Second):
		t.Fatal("the delivery never reached the target")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}
