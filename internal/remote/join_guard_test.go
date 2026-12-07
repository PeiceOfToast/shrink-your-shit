// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// A waiting request's machine id from another address is refused, and the row is untouched: the old secret still
// polls, the row keeps the first machine's name and address, and Allow gives the first machine its token.
func TestAWaitingMachineIDFromAnotherAddressIsRefused(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := joinPair(t, s, "Den PC", "10.0.0.2")

	stranger := askFrom("Stranger", "10.0.0.9")
	stranger.MachineID = "Den PC@10.0.0.2" // askFrom's id for the first machine
	if _, err := s.Join(ctx, stranger); !errors.Is(err, ErrMachineWaiting) {
		t.Fatalf("the same machine id from another address = %v; want ErrMachineWaiting", err)
	}
	if _, err := s.Poll(ctx, a.ID, a.Secret); err != nil {
		t.Fatalf("the first machine's secret stopped working: %v", err)
	}
	list, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "Den PC" || list[0].Address != "10.0.0.2" {
		t.Fatalf("the waiting row = %+v; want the first machine's name and address", list)
	}
	if _, err := s.Allow(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Poll(ctx, a.ID, a.Secret)
	if err != nil || got.State != "allowed" || got.Token == "" {
		t.Fatalf("the first machine after Allow = %+v, %v; want allowed with a token", got, err)
	}
}

// The same machine from the same address may ask again while waiting (a restart): one request, a new secret.
func TestTheSameAddressMayAskAgainWhileWaiting(t *testing.T) {
	s, _, _ := newTestStore(t)
	first := joinPair(t, s, "Den PC", "10.0.0.2")
	again := joinPair(t, s, "Den PC", "10.0.0.2")
	if again.ID != first.ID || again.Secret == first.Secret {
		t.Fatalf("a restart gave %+v after %+v; want the same request with a new secret", again, first)
	}
}

// Waiting is capped: the next join past JoinMaxWaiting is refused, and an answered request frees its place.
func TestTheWaitingCapRefusesTheNextJoin(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	for i := 0; i < JoinMaxWaiting; i++ {
		// One address per join: the per-address limit is not what this test is about.
		ask := askFrom(fmt.Sprintf("Machine %d", i), fmt.Sprintf("10.1.%d.%d", i/200, i%200+1))
		if _, err := s.Join(ctx, ask); err != nil {
			t.Fatalf("join %d of %d = %v", i+1, JoinMaxWaiting, err)
		}
	}
	over := askFrom("One too many", "10.2.0.1")
	if _, err := s.Join(ctx, over); !errors.Is(err, ErrTooManyWaiting) {
		t.Fatalf("join past the cap = %v; want ErrTooManyWaiting", err)
	}
}

// A denied machine stays denied after its request's TTL: the sweep removes waiting requests, never a denial.
func TestDeniedStaysDeniedPastItsTTL(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	j := joinPair(t, s, "Den PC", "10.0.0.2")
	if err := s.Deny(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	c.Advance(JoinTTL + time.Second)
	again := askFrom("Den PC", "10.0.0.2")
	if _, err := s.Join(ctx, again); !errors.Is(err, ErrJoinDenied) {
		t.Fatalf("the denied machine after its TTL = %v; want ErrJoinDenied", err)
	}
}

// A saved credential that cannot be read says how to recover: delete the file and join again.
func TestAnUnreadableCredentialSaysHowToJoinAgain(t *testing.T) {
	work := t.TempDir()
	path := filepath.Join(work, credentialName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := LoadCredential(work)
	want := "Delete " + path + " and join again with: syp worker --join <server>"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("an unreadable credential = %v; want it to say %q", err, want)
	}
}

// An Allow near the end of JoinTTL leaves the machine time to collect its token: the poll after the request's original
// time still returns it.
func TestAnAllowNearTheEndLeavesTheMachineTimeForItsToken(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	j := joinPair(t, s, "Den PC", "10.0.0.2")
	c.Advance(JoinTTL - time.Minute)
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatalf("allow near the end = %v", err)
	}
	c.Advance(2 * time.Minute) // past the request's original expiry
	got, err := s.Poll(ctx, j.ID, j.Secret)
	if err != nil || got.State != "allowed" || got.Token == "" {
		t.Fatalf("poll after the original expiry = %+v, %v; want the allowed token", got, err)
	}
}

// A machine id is refused past MaxMachineID and taken at exactly that length.
func TestAMachineIDIsCheckedAtItsLimit(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	long := askFrom("Long", "10.0.0.3")
	long.MachineID = strings.Repeat("m", MaxMachineID+1)
	if _, err := s.Join(ctx, long); !errors.Is(err, ErrBadMachine) {
		t.Fatalf("a %d-character machine id = %v; want ErrBadMachine", MaxMachineID+1, err)
	}
	edge := askFrom("Edge", "10.0.0.4")
	edge.MachineID = strings.Repeat("m", MaxMachineID)
	if _, err := s.Join(ctx, edge); err != nil {
		t.Fatalf("a %d-character machine id = %v; want it taken", MaxMachineID, err)
	}
}

// A machine that is denied and restarts asks again with the same machine id: the id was saved before its first request.
func TestTheMachineIDIsSavedBeforeTheFirstRequest(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MachineID string `json:"machineId"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		mu.Lock()
		seen = append(seen, body.MachineID)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":{"code":"join_denied","message":"This computer was not allowed to join."}}`)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	for i := 0; i < 2; i++ {
		c := &Client{Address: srv.URL, Name: "Den PC", WorkDir: work, Out: io.Discard,
			Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
		if err := c.Run(context.Background()); err == nil {
			t.Fatalf("run %d of a denied machine = nil; want the refusal", i+1)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] == "" || seen[0] != seen[1] {
		t.Fatalf("machine ids asked = %q; want two asks with the same non-empty id", seen)
	}
}

// A saved token the server refuses tells the person how to join again, and the file is left where it is.
func TestARefusedSavedTokenSaysHowToJoinAgain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"worker_token","message":"This worker was removed, or its token is no longer valid. Pair it again."}}`)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: srv.URL, Name: "Den PC", Token: "stale", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}
	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard,
		Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
	err := c.Run(context.Background())
	want := "Delete " + credentialPath(work) + " and join again: under the service, run sudo systemctl start syp-worker after deleting it; by hand, run syp worker --join " + srv.URL
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("a refused saved token = %v; want it to say %q", err, want)
	}
	if _, statErr := os.Stat(credentialPath(work)); statErr != nil {
		t.Fatalf("the credential file was removed: %v; it is left for the person to delete", statErr)
	}
}

// A join answered 409 join_waiting says the server's sentence, not that a job is no longer this machine's.
func TestAJoinWaitingAnswerSaysTheServersSentence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":{"code":"join_waiting","message":"A request from this machine is already waiting."}}`)
	}))
	t.Cleanup(srv.Close)
	c := &Client{Address: srv.URL, Name: "Den PC", WorkDir: t.TempDir(), Out: io.Discard,
		Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
	err := c.Run(context.Background())
	if err == nil || err.Error() != "A request from this machine is already waiting." {
		t.Fatalf("a join_waiting answer = %v; want exactly the server's sentence", err)
	}
	if errors.Is(err, ErrLeaseGone) {
		t.Fatalf("a join_waiting answer read as a lost lease: %v", err)
	}
}

// Concurrent joins from one address are held to the per-address limit: the count and the insert share a transaction.
func TestConcurrentJoinsFromOneAddressStayWithinTheLimit(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var accepted int32
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ask := askFrom(fmt.Sprintf("Machine %d", i), "10.9.9.9")
			ask.MachineID = fmt.Sprintf("race-%d", i)
			if _, err := s.Join(ctx, ask); err == nil {
				atomic.AddInt32(&accepted, 1)
			}
		}(i)
	}
	wg.Wait()
	if n := atomic.LoadInt32(&accepted); n > JoinRateLimit {
		t.Fatalf("%d concurrent joins from one address were accepted; the limit is %d", n, JoinRateLimit)
	}
}

// A worker whose request is waiting survives a restart: the restart polls that request, sends no second join, and
// takes the token once the request is allowed.
func TestAWaitingWorkerSurvivesARestart(t *testing.T) {
	var mu sync.Mutex
	joins, allowed := 0, false
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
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
				// The first run ends while its request waits: a restart, after the request is saved.
				cancel1()
			}
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"code":"unavailable","message":"not in this test"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	stub := func() (hw.Answer, bool) { return hw.Answer{}, false }

	first := &Client{Address: srv.URL, Name: "Den PC", WorkDir: work, Out: io.Discard, PollEvery: 5 * time.Millisecond, Answer: stub}
	if err := first.Run(ctx1); err == nil {
		t.Fatal("the first run ended with no error while its request waited")
	}
	saved, ok, err := LoadCredential(work)
	if err != nil || !ok || saved.PendingID != "req-1" || saved.PendingSecret != "s-1" {
		t.Fatalf("the waiting request was not saved: %+v (%v, %v)", saved, ok, err)
	}

	mu.Lock()
	allowed = true
	mu.Unlock()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	second := &Client{Address: srv.URL, Name: "Den PC", WorkDir: work, Out: io.Discard, PollEvery: 5 * time.Millisecond, Answer: stub}
	second.Run(ctx2) // ends with the timeout: the heartbeat keeps answering 503
	mu.Lock()
	n := joins
	mu.Unlock()
	if n != 1 {
		t.Fatalf("the restart sent %d join calls; want the waiting request polled, not a second join", n)
	}
	got, _, _ := LoadCredential(work)
	if got.Token != "tok-1" || got.WorkerID != "w-1" {
		t.Fatalf("the restarted worker's credential = %+v; want the allowed token", got)
	}
}

// Run returns on a refused saved token only after the goroutines it started have ended: no workLoop is left running to
// race whatever the caller does next. Checked from the goroutine dump, right when Run returns.
func TestRunLeavesNoWorkLoopRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"worker_token","message":"This worker was removed, or its token is no longer valid. Pair it again."}}`)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: srv.URL, Name: "Den PC", Token: "stale", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}
	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard,
		Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}
	// The limit makes a Run that never returns (a removed stop, say) fail here instead of hanging the package.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.Run(ctx)
	if ctx.Err() != nil {
		t.Fatal("Run did not return on its own: it was still running at the 10 s limit")
	}
	if err == nil {
		t.Fatal("a refused saved token ended the run with no error")
	}
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	if strings.Contains(string(buf), "(*Client).workLoop") {
		t.Fatalf("Run returned while its workLoop was still running:\n%s", buf)
	}
}
