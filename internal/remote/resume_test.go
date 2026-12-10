package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// A no-flag restart is a resume: it polls the request the machine sent, asks again when the server has lost it, and
// tells a denied machine so. It never says "hasn't joined" while it has a request or a token to go on.

// resumeServer answers the join wire. pending is the GET /join/{id} answer for the saved request (its status and body);
// joins counts POST /join calls, which answer denied so the run ends there.
type resumeServer struct {
	pendingStatus int
	pendingBody   string
	mu            sync.Mutex
	joins         int
	allowed       bool
}

func (s *resumeServer) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/worker/v2/join":
			s.joins++
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":{"code":"join_denied","message":"The person did not allow this computer."}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/worker/v2/join/old":
			w.WriteHeader(s.pendingStatus)
			io.WriteString(w, s.pendingBody)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"code":"unavailable","message":"not in this test"}}`)
		}
	}
}

func savedRequest(t *testing.T, work, server string) {
	t.Helper()
	if err := SaveCredential(work, Credential{Server: server, MachineID: "m1", PendingID: "old", PendingSecret: "s"}); err != nil {
		t.Fatal(err)
	}
}

func TestANoFlagRestartAsksAgainWhenTheServerLostItsRequest(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"not found": {http.StatusNotFound, `{"error":{"code":"join_not_found","message":"No such join request."}}`},
		"expired":   {http.StatusGone, `{"error":{"code":"join_expired","message":"The join request expired."}}`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := &resumeServer{pendingStatus: c.status, pendingBody: c.body}
			srv := httptest.NewServer(s.handler(t))
			t.Cleanup(srv.Close)
			work := t.TempDir()
			savedRequest(t, work, srv.URL)

			client := &Client{WorkDir: work, Out: io.Discard, Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
			err := client.Run(context.Background())
			if errors.Is(err, ErrNotJoined) {
				t.Fatalf("the restart said %v; it has a machine to ask for, so it asks again", err)
			}
			var refused *ErrJoinRefused
			if !errors.As(err, &refused) || refused.Code != "join_denied" {
				t.Fatalf("the restart = %v; want the new request's answer (join_denied)", err)
			}
			if s.joins != 1 {
				t.Fatalf("the restart sent %d join requests; want one new request", s.joins)
			}
		})
	}
}

func TestANoFlagRestartSaysNotAllowedForADeniedRequest(t *testing.T) {
	s := &resumeServer{pendingStatus: http.StatusForbidden,
		pendingBody: `{"error":{"code":"join_denied","message":"The person did not allow this computer."}}`}
	srv := httptest.NewServer(s.handler(t))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	savedRequest(t, work, srv.URL)

	client := &Client{WorkDir: work, Out: io.Discard, Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
	err := client.Run(context.Background())
	var refused *ErrJoinRefused
	if !errors.As(err, &refused) || refused.Code != "join_denied" || refused.Message != "The person did not allow this computer." {
		t.Fatalf("a denied request's restart = %v; want the server's not-allowed sentence", err)
	}
	if errors.Is(err, ErrNotJoined) {
		t.Fatal("a denied machine was told it hasn't joined")
	}
	if s.joins != 0 {
		t.Fatalf("a denied request's restart sent %d new requests; want none", s.joins)
	}
}

// Joining another server while this machine holds a token for one keeps that token until the new join is allowed:
// a denied join leaves the first server resumable.
func TestJoiningAnotherServerKeepsTheSavedToken(t *testing.T) {
	// The other server takes the request (a pending answer) and then denies it, so the join is past its ask.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/worker/v2/join":
			io.WriteString(w, `{"id":"req-b","secret":"s-b","expiresAt":"2030-01-01T00:00:00Z"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/worker/v2/join/req-b":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":{"code":"join_denied","message":"The person did not allow this computer."}}`)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(other.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(first.Close)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: first.URL, WorkerID: "w-a", Name: "Den PC", Token: "tok-a", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}

	client := &Client{Address: other.URL, WorkDir: work, Out: io.Discard, Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
	// A denial comes on the first poll (JoinPollEvery is 2 s). A regression that resumes the first server instead keeps the
	// run going: the deadline makes that a clean failure, not a hang until the package's timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := client.Run(ctx)
	if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatal("the join was still going after 10 s: the client did not ask the other server (it resumed the first one)")
	}
	if err == nil {
		t.Fatal("a denied join ended with no error")
	}
	got, ok, err := LoadCredential(work)
	if err != nil || !ok || got.Token != "tok-a" || got.Server != first.URL {
		t.Fatalf("after a denied join to another server the credential = %+v (%v, %v); want the first server's token kept", got, ok, err)
	}
}

// A restart with no --join while a request waits takes the token once the request is allowed.
func TestANoFlagRestartTakesTheTokenOfAWaitingRequest(t *testing.T) {
	var mu sync.Mutex
	joins, allowed := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/worker/v2/join":
			joins++
			io.WriteString(w, `{"id":"req-1","secret":"s-1","expiresAt":"2030-01-01T00:00:00Z"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/worker/v2/join/req-1":
			if allowed {
				io.WriteString(w, `{"state":"allowed","workerId":"w-1","name":"Worker-001","token":"tok-1"}`)
			} else {
				io.WriteString(w, `{"state":"pending"}`)
			}
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"code":"unavailable","message":"not in this test"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	stub := func() (hw.Answer, bool) { return hw.Answer{}, false }

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	first := &Client{Address: srv.URL, Name: "Den PC", WorkDir: work, Out: io.Discard, PollEvery: 5 * time.Millisecond, Answer: stub}
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel1() // the restart: the request is saved and waiting
	}()
	_ = first.Run(ctx1)
	if saved, ok, err := LoadCredential(work); err != nil || !ok || saved.PendingID != "req-1" {
		t.Fatalf("the waiting request was not saved: %+v (%v, %v)", saved, ok, err)
	}

	mu.Lock()
	allowed = true
	mu.Unlock()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	second := &Client{WorkDir: work, Name: "Den PC", Out: io.Discard, PollEvery: 5 * time.Millisecond, Answer: stub}
	_ = second.Run(ctx2) // ends with the timeout: the heartbeat keeps answering 503

	mu.Lock()
	n := joins
	mu.Unlock()
	if n != 1 {
		t.Fatalf("the no-flag restart sent %d join calls; want the waiting request polled, not a second join", n)
	}
	if got, _, _ := LoadCredential(work); got.Token != "tok-1" || got.WorkerID != "w-1" {
		t.Fatalf("the restarted worker's credential = %+v; want the allowed token", got)
	}
}
