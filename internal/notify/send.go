// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// A message gets this many tries before the send is recorded as failed: the first, then two more
// with a widening wait. boundedTimeout bounds one POST.
const (
	tries          = 3
	attemptTimeout = 5 * time.Second
	eventTimeout   = 30 * time.Second
)

var retryWaits = []time.Duration{time.Second, 2 * time.Second}

// Message is one worthwhile event, ready to send to a target.
type Message struct {
	Code string
	Name string
	Text string
	At   time.Time
	// Link is the page the message is about, made from the app's address. Empty when the person has
	// not set one, which sends names only.
	Link string
}

// TestMessage is what a Test sends: one sentence saying it is a test, so nobody mistakes it for a
// delivery.
func TestMessage(at time.Time, linkBase *string) Message {
	msg := Message{Code: "test", Name: "Test message", Text: "This is a test message.", At: at}
	if linkBase != nil {
		msg.Link = strings.TrimRight(*linkBase, "/")
	}
	return msg
}

// Sender posts a message to one target's address, retrying what looks worth retrying. The response
// message names the kind and the answer at most: never the address, which is what makes a webhook work.
type Sender struct {
	// Client posts the requests. Nil means an http.Client.
	Client *http.Client
	// Timeout bounds one POST. Zero means attemptTimeout.
	Timeout time.Duration
	// Waits are the pauses before the retries, after the first try. Nil means retryWaits.
	Waits []time.Duration
}

// Send posts msg to address and answers whether it was delivered and one plain sentence about it. The
// sentence never holds the address: a person's failure message names the host at most.
func (s *Sender) Send(ctx context.Context, kind, address string, msg Message) (bool, string) {
	waits := s.Waits
	if waits == nil {
		waits = retryWaits
	}
	ok, said := false, ""
	for attempt := 0; attempt < tries; attempt++ {
		if attempt > 0 {
			wait := waits[len(waits)-1]
			if attempt-1 < len(waits) {
				wait = waits[attempt-1]
			}
			select {
			case <-ctx.Done():
				if said == "" {
					said = noAnswer()
				}
				return false, said
			case <-time.After(wait):
			}
		}
		status, err := s.post(ctx, kind, address, msg)
		if err != nil {
			ok, said = false, noAnswer()
			continue
		}
		ok, said = answer(kind, status)
		if ok || !worthRetrying(status) {
			return ok, said
		}
	}
	return ok, said
}

// noAnswer is the sentence for a send nothing answered.
func noAnswer() string { return "Didn't answer. Check the address." }

// worthRetrying says whether an answer is the target's own refusal (no retry helps) or a passing
// problem (ask again).
func worthRetrying(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500
}

// answer makes the sentence for a status. Discord names a wrong or deleted webhook, which is the one
// answer a person can act on.
func answer(kind string, status int) (bool, string) {
	name := "The webhook"
	if kind == KindDiscord {
		name = "Discord"
	}
	if status >= 200 && status < 300 {
		return true, fmt.Sprintf("Sent. %s answered %d.", name, status)
	}
	if kind == KindDiscord && (status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound) {
		return false, fmt.Sprintf("Discord answered %d: the webhook URL is wrong or was deleted.", status)
	}
	return false, fmt.Sprintf("%s answered %d.", name, status)
}

// post makes one attempt and answers the status it got.
func (s *Sender) post(ctx context.Context, kind, address string, msg Message) (int, error) {
	client := s.Client
	if client == nil {
		client = &http.Client{}
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = attemptTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := payload(kind, msg)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "shrink-your-shit")
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	// The answer's body is not read: it can hold the service's words, which are not ours to repeat,
	// and nothing in it changes what the send did.
	res.Body.Close()
	return res.StatusCode, nil
}

// webhookBody is a generic webhook's JSON: what happened, its name, the sentence, when, and the link.
type webhookBody struct {
	Event   string    `json:"event"`
	Name    string    `json:"name"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	Link    string    `json:"link,omitempty"`
}

// discordBody is Discord's own webhook shape: one content string.
type discordBody struct {
	Content string `json:"content"`
}

// payload makes the body for a kind.
func payload(kind string, msg Message) ([]byte, error) {
	if kind == KindDiscord {
		return json.Marshal(discordBody{Content: discordContent(msg)})
	}
	return json.Marshal(webhookBody{Event: msg.Code, Name: msg.Name, Message: msg.Text, At: msg.At, Link: msg.Link})
}

// discordContent joins the name, the sentence and the link. Discord refuses content over 2000
// characters, so this keeps well under it.
func discordContent(msg Message) string {
	out := msg.Name
	if msg.Text != "" && msg.Text != msg.Name {
		out += " — " + msg.Text
	}
	if msg.Link != "" {
		out += "\n" + msg.Link
	}
	if r := []rune(out); len(r) > 1900 {
		out = string(r[:1900])
	}
	return out
}

// EventCode says which of the page's events an event is, or false when it is not one the app sends.
// The page lists more events than the bus carries today: those are listed so a person can subscribe
// before the app can send them.
func EventCode(ev events.Event) (string, bool) {
	switch {
	case ev.Code == "health.failed":
		return "health.failed", true
	case ev.Kind == events.KindFailed:
		return "job.failed", true
	case ev.Kind == events.KindDone:
		return "job.done", true
	case ev.Kind == events.KindShareDown:
		return "share.down", true
	}
	return "", false
}

// linkFor makes the page a message is about, or "" when the app's address is unset.
func linkFor(base string, ev events.Event) string {
	if base == "" {
		return ""
	}
	base = strings.TrimRight(base, "/")
	switch {
	case ev.Kind == events.KindShareDown:
		return base + "/settings/shares"
	case ev.Code == "health.failed":
		return base + "/settings/health"
	case ev.JobID != 0:
		return fmt.Sprintf("%s/jobs/%d", base, ev.JobID)
	}
	return base
}

// messageFor makes the message an event sends.
func messageFor(code string, ev events.Event, linkBase *string) Message {
	msg := Message{Code: code, Name: eventName(code), Text: ev.Message, At: ev.TS}
	if msg.Text == "" {
		msg.Text = msg.Name
	}
	if linkBase != nil {
		msg.Link = linkFor(*linkBase, ev)
	}
	return msg
}

// Deliverer sends the bus's events to the targets that list them. Run is one goroutine: it reads the
// bus and sends, so a slow target never holds a job or another page.
type Deliverer struct {
	Store  *Store
	Bus    *events.Bus
	Sender *Sender
	// Timeout bounds the sends one event causes. Zero means eventTimeout.
	Timeout time.Duration
	// Stderr receives one line per failed send. A line names the event and the target's id, never the
	// address.
	Stderr io.Writer
}

// Run subscribes to the bus and sends until ctx is done.
func (d *Deliverer) Run(ctx context.Context) {
	ch, cancel := d.Bus.Subscribe(events.Filter{})
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			d.deliver(ctx, ev)
		}
	}
}

// deliver sends one event to every enabled target that lists it and records each send.
func (d *Deliverer) deliver(ctx context.Context, ev events.Event) {
	code, ok := EventCode(ev)
	if !ok {
		return
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = eventTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, linkBase, err := d.Store.Settings(ctx)
	if err != nil {
		d.note("read the notification settings: %v", err)
		return
	}
	targets, err := d.Store.List(ctx)
	if err != nil {
		d.note("read the notification targets: %v", err)
		return
	}
	msg := messageFor(code, ev, linkBase)
	for _, t := range targets {
		if !t.Enabled || !lists(t.Events, code) {
			continue
		}
		// The opened target is what is sent: a change made since the list read must not be bypassed.
		sv, err := d.Store.open(ctx, t.ID)
		if err != nil {
			d.note("open target %s: %v", t.ID, err)
			continue
		}
		if !sv.Enabled || !lists(sv.Events, code) {
			continue
		}
		sender := d.Sender
		if sender == nil {
			sender = &Sender{}
		}
		ok, said := sender.Send(ctx, sv.Kind, sv.URL, msg)
		if err := d.Store.record(ctx, t.ID, ok, said, d.Store.clock()); err != nil {
			d.note("record the send to %s: %v", t.ID, err)
		}
		if !ok {
			d.note("send %s to %s: %s", code, t.ID, said)
		}
	}
}

// note writes one line about a send. Callers pass only ids and fixed sentences: an address never
// reaches a log.
func (d *Deliverer) note(format string, args ...any) {
	out := d.Stderr
	if out == nil {
		out = os.Stderr
	}
	fmt.Fprintf(out, "notify: "+format+"\n", args...)
}

// lists says whether a target's events include code.
func lists(events []string, code string) bool {
	for _, c := range events {
		if c == code {
			return true
		}
	}
	return false
}
