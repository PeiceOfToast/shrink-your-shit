// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// waitUntil fails the test with what if cond is still false after a few seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited 5 s for %s", what)
		}
	}
}

// TestADroppedStreamLeavesNoSubscriber opens and drops both streams many times. A live stream holds one bus
// subscription; once the client goes, the handler must give it back, or a long-lived server keeps one subscription
// (and its goroutine) per reconnect that ever came back. Mutant: removing either handler's defer unsub() leaves the
// count up, and this test fails on that stream's first cycle.
func TestADroppedStreamLeavesNoSubscriber(t *testing.T) {
	f := newJobsFixture(t)
	ts := streamServer(t, f)
	cookie := f.cookie.String()
	base := f.e.bus.SubscriberCount()
	for _, path := range []string{"/api/v2/events", "/api/v2/log/stream"} {
		for i := 0; i < 8; i++ {
			frames, body := openStream(t, ts, cookie, path, "")
			waitUntil(t, path+" to subscribe", func() bool { return f.e.bus.SubscriberCount() == base+1 })
			_ = frames
			body.Close()
			waitUntil(t, path+" to give its subscription back after the client went",
				func() bool { return f.e.bus.SubscriberCount() == base })
		}
	}
}

// stuckWriter is a stream's response writer whose Write waits until release is closed: a client that has stopped
// reading, so its handler is stuck in the middle of one frame.
type stuckWriter struct {
	h       http.Header
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func newStuckWriter() *stuckWriter {
	return &stuckWriter{h: http.Header{}, started: make(chan struct{}), release: make(chan struct{})}
}

func (w *stuckWriter) Header() http.Header { return w.h }
func (w *stuckWriter) WriteHeader(int)     {}
func (w *stuckWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}
func (w *stuckWriter) Flush() {}

// TestASlowStreamClientNeverBlocksAnother: one client stops reading, so its handler blocks writing a frame. The bus
// must not wait on it, and another client's stream must still get every frame. Mutant: a blocking send in
// Bus.Emit stops the reading client at the first full subscriber buffer, far short of total.
func TestASlowStreamClientNeverBlocksAnother(t *testing.T) {
	f := newJobsFixture(t)
	ts := streamServer(t, f)
	cookie := f.cookie.String()
	base := f.e.bus.SubscriberCount()

	sw := newStuckWriter()
	ctx, cancel := context.WithCancel(context.Background())
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		f.e.srv.stream(sw, httptest.NewRequest(http.MethodGet, "/api/v2/events", nil).WithContext(ctx))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
		}
	})
	waitUntil(t, "the slow client to subscribe", func() bool { return f.e.bus.SubscriberCount() == base+1 })

	frames, body := openStream(t, ts, cookie, "/api/v2/events", "")
	defer body.Close()
	waitUntil(t, "the reading client to subscribe", func() bool { return f.e.bus.SubscriberCount() == base+2 })

	// More progress frames than a subscription holds, so the stuck client's channel fills. The pace is one the
	// reading client's handler can keep up with: a burst faster than any handler would drop the reader too (the
	// bus's own rule), which is not what this test is about.
	const total = 400
	emitted := make(chan struct{})
	go func() {
		defer close(emitted)
		for i := 0; i < total; i++ {
			_ = f.e.bus.Emit(events.Event{JobID: f.waiting, Kind: events.KindProgress, Level: events.LevelInfo,
				Source: "test", Message: "step", Progress: &events.Progress{Pct: float64(i + 1)}})
			time.Sleep(5 * time.Millisecond)
		}
	}()

	got := 0
	for got < total {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatalf("the reading client's stream ended after %d of %d progress frames", got, total)
			}
			if fr.event == "progress" {
				got++
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the reading client got %d of %d progress frames while another client stopped reading", got, total)
		}
	}
	select {
	case <-sw.started:
	default:
		t.Fatal("the slow client's handler never blocked on a frame; this test did not set up a stuck client")
	}
	waitUntil(t, "the bus to drop the stuck client's subscription",
		func() bool { return f.e.bus.SubscriberCount() == base+1 })
	close(sw.release)
}
