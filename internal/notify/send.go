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
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// A message gets this many tries before the send is recorded as failed: the first, then two more
// with a widening wait. attemptTimeout bounds one POST; sendTimeout bounds one message's whole send.
const (
	tries          = 3
	attemptTimeout = 5 * time.Second
	sendTimeout    = 30 * time.Second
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

// EventCode says which of the page's events a bus event is, or false when it is not one the bus carries.
// batch.finished is not here: the summary sends it on its own, because no single bus event says when
// the work that finished is the whole of it.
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

// Deliverer sends the bus's events to the targets that list them. One goroutine reads the bus and hands
// each event to a queue per target; each target's queue has its own sender goroutine. A target that
// stops answering fills its own queue and drops its own oldest messages, so it never holds the bus, a
// job or another target.
//
// The bus drops a subscriber that falls behind (it closes the channel), so Run takes a fresh
// subscription when that happens and says once that some events were missed. Without that, one hung
// target during a burst ends delivery for good: every later notification is lost until a restart.
type Deliverer struct {
	Store  *Store
	Bus    *events.Bus
	Sender *Sender
	// Timeout bounds one message's send. Zero means sendTimeout.
	Timeout time.Duration
	// Stderr receives one line per failed send and per stall. A line names the event and the target's
	// id, never the address.
	Stderr io.Writer
	// Subscribed, when set, is called after Run takes a subscription. A test sets it to know the
	// reader is listening before it emits; Run calls it again after a resubscribe.
	Subscribed func()
}

// queueDepth bounds what waits for one target. A burst may lose the oldest waiting messages of a target
// that cannot keep up; it must not lose the bus, so this stays small.
const queueDepth = 32

// droppedSentence is what a person sees as the target's last result when it could not keep up.
const droppedSentence = "Some notifications were dropped: the target could not keep up."

// outbox is one message with the address it was opened from, ready for a target's sender.
type outbox struct {
	kind    string
	address string
	msg     Message
}

// targetQueue is one target's waiting messages, and what its sender goroutine knows about it.
type targetQueue struct {
	ch      chan outbox
	mu      sync.Mutex
	dropped int // since the target last answered; guarded by mu
}

// runner is one Run. It owns the queues of that run, so its target goroutines stop with it.
type runner struct {
	d        *Deliverer
	mu       sync.Mutex
	queues   map[string]*targetQueue
	wg       sync.WaitGroup // the target sender goroutines
	saidDrop bool
}

// Run subscribes to the bus and delivers until ctx is done or the bus closes. A subscriber the bus drops
// for falling behind is replaced, so a burst never ends delivery for good. It returns only after every
// sender goroutine has stopped, so nothing touches the store once Run is done.
func (d *Deliverer) Run(ctx context.Context) {
	runCtx, stop := context.WithCancel(ctx)
	r := &runner{d: d, queues: map[string]*targetQueue{}}
	defer r.wg.Wait() // after stop: the senders see the cancellation, then Run waits for them
	defer stop()
	for {
		ch, cancel := d.Bus.Subscribe(events.Filter{})
		if d.Subscribed != nil {
			d.Subscribed()
		}
		closed := r.read(runCtx, ch)
		cancel()
		if !closed || runCtx.Err() != nil || d.Bus.Closed() {
			return
		}
		// The bus dropped this subscriber for falling behind. It gives no count, so say once that some
		// events were missed, then listen again for the ones still to come.
		if !r.saidDrop {
			r.saidDrop = true
			d.note("fell behind the event bus; some notifications were missed, and later events still arrive")
		}
	}
}

// read hands events to the targets' queues until ch is closed. It answers whether the close was the
// bus's (true) or ctx's (false).
func (r *runner) read(ctx context.Context, ch <-chan events.Event) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case ev, ok := <-ch:
			if !ok {
				return true
			}
			r.deliver(ctx, ev)
		}
	}
}

// deliver hands one event to every enabled target that lists it. It only reads and enqueues: the sends
// happen on each target's own goroutine.
func (r *runner) deliver(ctx context.Context, ev events.Event) {
	code, ok := EventCode(ev)
	if !ok {
		return
	}
	_, linkBase, err := r.d.Store.Settings(ctx)
	if err != nil {
		r.d.note("read the notification settings: %v", err)
		return
	}
	targets, err := r.d.Store.List(ctx)
	if err != nil {
		r.d.note("read the notification targets: %v", err)
		return
	}
	msg := messageFor(code, ev, linkBase)
	for _, t := range targets {
		if !t.Enabled || !lists(t.Events, code) {
			continue
		}
		// The opened target is what is sent: a change made since the list read must not be bypassed.
		sv, err := r.d.Store.open(ctx, t.ID)
		if err != nil {
			r.d.note("open target %s: %v", t.ID, err)
			continue
		}
		if !sv.Enabled || !lists(sv.Events, code) {
			continue
		}
		r.push(ctx, t.ID, outbox{kind: sv.Kind, address: sv.URL, msg: msg})
	}
}

// push queues one message for one target. When that target's queue is full its oldest waiting message
// is dropped, and the target is told once per stall that messages were dropped: the other targets keep
// flowing.
func (r *runner) push(ctx context.Context, id string, item outbox) {
	q := r.queue(ctx, id)
	select {
	case q.ch <- item:
		return
	default:
	}
	// Full: make room by dropping the message that has waited longest.
	select {
	case <-q.ch:
	default:
	}
	select {
	case q.ch <- item:
	default:
	}
	r.recordDrop(ctx, id, q)
}

// queue is a target's queue and sender, started on first use.
func (r *runner) queue(ctx context.Context, id string) *targetQueue {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q, ok := r.queues[id]; ok {
		return q
	}
	q := &targetQueue{ch: make(chan outbox, queueDepth)}
	r.queues[id] = q
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.send(ctx, id, q)
	}()
	return q
}

// recordDrop notes on the target that notifications were dropped. One record per stall: the count
// clears when the target answers again, so a long stall is one failure, not hundreds of writes.
func (r *runner) recordDrop(ctx context.Context, id string, q *targetQueue) {
	q.mu.Lock()
	q.dropped++
	first := q.dropped == 1
	q.mu.Unlock()
	if !first || ctx.Err() != nil {
		return
	}
	if err := r.d.Store.record(ctx, id, false, droppedSentence, r.d.Store.clock()); err != nil {
		r.d.note("record the dropped notifications to %s: %v", id, err)
	}
}

// send delivers one target's queue until ctx ends.
func (r *runner) send(ctx context.Context, id string, q *targetQueue) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-q.ch:
			r.sendOne(ctx, id, q, item)
		}
	}
}

// sendOne sends one message and records what it did.
func (r *runner) sendOne(ctx context.Context, id string, q *targetQueue, item outbox) {
	timeout := r.d.Timeout
	if timeout <= 0 {
		timeout = sendTimeout
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sender := r.d.Sender
	if sender == nil {
		sender = &Sender{}
	}
	ok, said := sender.Send(sctx, item.kind, item.address, item.msg)
	if ctx.Err() != nil {
		// The app is stopping: nothing is written that would outlive the store.
		return
	}
	if err := r.d.Store.record(ctx, id, ok, said, r.d.Store.clock()); err != nil {
		r.d.note("record the send to %s: %v", id, err)
	}
	// A fresh result replaces the drop note: the next stall says it was dropped again.
	q.mu.Lock()
	q.dropped = 0
	q.mu.Unlock()
	if !ok {
		r.d.note("send %s to %s: %s", item.msg.Code, id, said)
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
