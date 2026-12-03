package remote

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// testClock is moved by hand; sleeps are recorded, never waited for.
type testClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *testClock) Sleep(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sleeps = append(c.sleeps, d)
}

func (c *testClock) Sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.sleeps...)
}

// newTestStore opens the real database with the worker and pairing migrations, wired to a hand clock.
// The workers package is imported for its migration 13, which the pairing columns alter.
func newTestStore(t *testing.T) (*Store, *store.DB, *testClock) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	c := &testClock{now: time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC)}
	s := Open(db)
	s.Now = c.Now
	s.Sleep = c.Sleep
	return s, db, c
}

func joinPair(t *testing.T, s *Store, name, address string) (Join, string) {
	t.Helper()
	p, err := s.CreatePairing(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Join(context.Background(), p.Code, name, address, "test; api=1")
	if err != nil {
		t.Fatal(err)
	}
	return j, p.ID
}

func TestPairingCodeLivesTenMinutes(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	p, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// One second before its time the code still works.
	c.Advance(PairingTTL - time.Second)
	if _, err := s.Join(ctx, p.Code, "Den PC", "10.0.0.2", ""); err != nil {
		t.Fatalf("join one second before the end: %v", err)
	}
	// At its time it does not, and the refusal waits like any other wrong code.
	c.Advance(time.Second)
	if _, err := s.Join(ctx, p.Code, "Den PC", "10.0.0.2", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("join at the end = %v, want ErrBadCode", err)
	}
	if got := c.Sleeps(); len(got) != 1 || got[0] != PairingFailDelay {
		t.Fatalf("sleeps = %v, want one %s", got, PairingFailDelay)
	}
}

// TestPairingCodeIsSingleUse: the first join takes the code. A second join with the same code is a
// wrong code in every way — the same sentence, the same wait — and files no second request.
func TestPairingCodeIsSingleUse(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	p, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Join(ctx, p.Code, "Den PC", "10.0.0.2", "")
	if err != nil {
		t.Fatalf("the first join: %v", err)
	}
	if _, err := s.Join(ctx, p.Code, "Other PC", "10.0.0.3", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("a second join with the used code = %v, want ErrBadCode", err)
	}
	if got := c.Sleeps(); len(got) != 1 || got[0] != PairingFailDelay {
		t.Fatalf("sleeps = %v, want one %s", got, PairingFailDelay)
	}
	// Only the first machine waits for the person, and the code itself is gone.
	pending, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != first.ID {
		t.Fatalf("waiting requests = %+v, want only the first join's", pending)
	}
	var left int
	if err := db.Read().QueryRow(`SELECT count(*) FROM worker_pairings`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d pairings left after the code was used, want 0", left)
	}
	// The page's wait on the used-up code still answers the request that used it.
	waited, err := s.WaitJoinRequest(ctx, p.ID)
	if err != nil || waited.ID != first.ID {
		t.Fatalf("the page's wait on the used code = %+v, %v", waited, err)
	}
}

func TestFailedJoinWaits(t *testing.T) {
	s, _, c := newTestStore(t)
	if _, err := s.Join(context.Background(), "not-a-code", "Den PC", "10.0.0.2", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("wrong code = %v, want ErrBadCode", err)
	}
	if got := c.Sleeps(); len(got) != 1 || got[0] != PairingFailDelay {
		t.Fatalf("sleeps = %v, want one %s", got, PairingFailDelay)
	}
}

func TestTenFailuresBlockOneAddress(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	for i := 0; i < PairingFailLimit; i++ {
		if _, err := s.Join(ctx, "not-a-code", "Den PC", "10.0.0.2", ""); !errors.Is(err, ErrBadCode) {
			t.Fatalf("failure %d = %v, want ErrBadCode", i+1, err)
		}
	}
	if _, err := s.Join(ctx, "not-a-code", "Den PC", "10.0.0.2", ""); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("blocked address = %v, want ErrTooManyTries", err)
	}
	if got := c.Sleeps(); len(got) != PairingFailLimit {
		t.Fatalf("%d waits, want %d: a blocked attempt answers at once", len(got), PairingFailLimit)
	}
	// Another address is not blocked by this one's failures.
	if _, err := s.Join(ctx, "not-a-code", "Den PC", "10.0.0.3", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("another address = %v, want ErrBadCode", err)
	}
	// The block lifts once the window has passed.
	c.Advance(PairingFailWindow)
	if _, err := s.Join(ctx, "not-a-code", "Den PC", "10.0.0.2", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("after the window = %v, want ErrBadCode", err)
	}
}

func TestWrongSecretLearnsNothing(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	j, _ := joinPair(t, s, "Den PC", "10.0.0.2")
	// A wrong secret and an id that does not exist answer the same.
	if _, err := s.Poll(ctx, j.ID, "wrong-secret"); !errors.Is(err, ErrJoinNotFound) {
		t.Fatalf("wrong secret = %v, want ErrJoinNotFound", err)
	}
	if _, err := s.Poll(ctx, "no-such-request", j.Secret); !errors.Is(err, ErrJoinNotFound) {
		t.Fatalf("unknown id = %v, want ErrJoinNotFound", err)
	}
	// The right secret answers where the request stands.
	a, err := s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if a.State != "pending" {
		t.Fatalf("state = %q, want pending", a.State)
	}
}

func TestAllowGivesTheWorkerItsToken(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	j, _ := joinPair(t, s, "Den PC", "10.0.0.2")
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	a, err := s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if a.State != "allowed" || a.Token == "" || a.WorkerID == "" {
		t.Fatalf("allowed answer = %+v", a)
	}
	// The token is kept as a hash, not as itself.
	var plain, hashed int
	if err := db.Read().QueryRow(`SELECT count(*) FROM worker_tokens WHERE token_hash = ?`, a.Token).Scan(&plain); err != nil {
		t.Fatal(err)
	}
	if err := db.Read().QueryRow(`SELECT count(*) FROM worker_tokens WHERE token_hash = ?`, hashSecret(a.Token)).Scan(&hashed); err != nil {
		t.Fatal(err)
	}
	if plain != 0 || hashed != 1 {
		t.Fatalf("token stored plain %d, hashed %d", plain, hashed)
	}
	// The first hello clears the plaintext the poll picks up, and the token names the worker.
	if _, err := s.Hello(ctx, a.Token, "1.2; api=1"); err != nil {
		t.Fatal(err)
	}
	a, err = s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if a.Token != "" {
		t.Fatalf("the plaintext token is still on the request after a hello")
	}
	if _, err := s.Allow(ctx, j.ID); !errors.Is(err, ErrRequestAnswered) {
		t.Fatalf("a second Allow = %v, want ErrRequestAnswered", err)
	}
}

func TestDenyEndsTheRequest(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	j, _ := joinPair(t, s, "Den PC", "10.0.0.2")
	if err := s.Deny(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Poll(ctx, j.ID, j.Secret); !errors.Is(err, ErrJoinDenied) {
		t.Fatalf("poll after deny = %v, want ErrJoinDenied", err)
	}
	if _, err := s.Allow(ctx, j.ID); !errors.Is(err, ErrRequestAnswered) {
		t.Fatalf("Allow after Deny = %v, want ErrRequestAnswered", err)
	}
	if err := s.Deny(ctx, j.ID); !errors.Is(err, ErrRequestAnswered) {
		t.Fatalf("a second Deny = %v, want ErrRequestAnswered", err)
	}
}

// TestExpiredJoinTokenIsCleared: the plaintext token a join request holds is gone once the request has
// run out, even if the machine never polls, and a poll then says the request expired rather than
// handing the token out.
func TestExpiredJoinTokenIsCleared(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	j, _ := joinPair(t, s, "Den PC", "10.0.0.2")
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	tokenOnRequest := func() string {
		t.Helper()
		var token string
		if err := db.Read().QueryRow(`SELECT token FROM worker_join_requests WHERE id = ?`, j.ID).Scan(&token); err != nil {
			t.Fatal(err)
		}
		return token
	}
	if tokenOnRequest() == "" {
		t.Fatal("no plaintext token on the request for the machine to collect")
	}
	// The machine never polls: past the request's time, touching the tables clears the token.
	c.Advance(JoinTTL)
	if _, err := s.Pending(ctx); err != nil {
		t.Fatal(err)
	}
	if got := tokenOnRequest(); got != "" {
		t.Fatalf("the plaintext token outlived the request: %q", got)
	}
	if _, err := s.Poll(ctx, j.ID, j.Secret); !errors.Is(err, ErrJoinExpired) {
		t.Fatalf("poll past the request's time = %v, want ErrJoinExpired", err)
	}
}

// allowNew joins host from address, allows it, and returns the worker id and name its poll learns.
func allowNew(t *testing.T, s *Store, host, address string) (string, string, string) {
	t.Helper()
	ctx := context.Background()
	j, _ := joinPair(t, s, host, address)
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	a, err := s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	return a.WorkerID, a.Name, a.Token
}

// The server names each allowed worker in join order, and a removed worker's number is not reused.
func TestWorkerNamesCountUpAndNeverReuse(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	id1, name1, _ := allowNew(t, s, "Den PC", "10.0.0.1")
	id2, name2, _ := allowNew(t, s, "Den PC", "10.0.0.2")
	_, name3, _ := allowNew(t, s, "Shed", "10.0.0.3")
	for want, got := range map[string]string{"Worker-001": name1, "Worker-002": name2, "Worker-003": name3} {
		if want != got {
			t.Fatalf("joined as %q, want %q", got, want)
		}
	}
	if err := s.Remove(ctx, id2); err != nil {
		t.Fatal(err)
	}
	_, name4, _ := allowNew(t, s, "Den PC", "10.0.0.4")
	if name4 != "Worker-004" {
		t.Fatalf("after removing Worker-002 the next join is %q, want Worker-004", name4)
	}
	if id1 == "" {
		t.Fatal("first worker has no id")
	}
}

// Two machines with the same hostname make two workers, and both tokens keep working: a join never
// takes over or revokes another paired worker.
func TestSameHostnameMakesTwoWorkers(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	idA, nameA, tokA := allowNew(t, s, "syp-test", "10.0.0.2")
	idB, nameB, tokB := allowNew(t, s, "syp-test", "10.0.0.9")
	if idA == idB || nameA == nameB {
		t.Fatalf("two joins from one hostname made %s/%s and %s/%s", idA, nameA, idB, nameB)
	}
	if _, err := s.Hello(ctx, tokA, ""); err != nil {
		t.Fatalf("the first worker's token was revoked: %v", err)
	}
	if _, err := s.Hello(ctx, tokB, ""); err != nil {
		t.Fatalf("the second worker's token: %v", err)
	}
	// Both rows keep the hostname the machines joined with, under their own addresses.
	for _, id := range []string{idA, idB} {
		var host, addr string
		if err := db.Read().QueryRow(`SELECT hostname, address FROM workers WHERE id = ?`, id).Scan(&host, &addr); err != nil {
			t.Fatal(err)
		}
		if host != "syp-test" {
			t.Fatalf("worker %s hostname = %q, want syp-test", id, host)
		}
	}
}

func TestPresenceAndRemove(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	// This computer's own worker is never removable.
	if err := s.Remove(ctx, workers.LocalID); !errors.Is(err, ErrLocalWorker) {
		t.Fatalf("remove local = %v, want ErrLocalWorker", err)
	}
	// A join from a machine called like this computer gets a Worker-NNN of its own; the local worker is untouched.
	if _, name, _ := allowNew(t, s, "This computer", "10.0.0.2"); name == "This computer" {
		t.Fatalf("a join took the local worker's name")
	}

	j, _ := joinPair(t, s, "Den PC", "10.0.0.2")
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	a, err := s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	// Not heard from yet: offline, and removable.
	if _, ok, err := s.Presence(ctx, a.WorkerID); err != nil || ok {
		t.Fatalf("presence before a hello = ok %v, err %v", ok, err)
	}
	if err := s.Remove(ctx, a.WorkerID); err != nil {
		t.Fatalf("remove before a hello: %v", err)
	}

	j, _ = joinPair(t, s, "Den PC", "10.0.0.2")
	if _, err := s.Allow(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	a, err = s.Poll(ctx, j.ID, j.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Hello(ctx, a.Token, "1.2; api=1"); err != nil {
		t.Fatal(err)
	}
	if last, ok, err := s.Presence(ctx, a.WorkerID); err != nil || !ok || !last.Equal(c.Now()) {
		t.Fatalf("presence after a hello = %v, %v, %v", last, ok, err)
	}
	if err := s.Remove(ctx, a.WorkerID); !errors.Is(err, ErrOnline) {
		t.Fatalf("remove online = %v, want ErrOnline", err)
	}
	c.Advance(OfflineAfter + time.Second)
	if err := s.Remove(ctx, a.WorkerID); err != nil {
		t.Fatalf("remove after the offline wait: %v", err)
	}
	if _, _, err := s.Presence(ctx, a.WorkerID); !errors.Is(err, ErrWorkerNotFound) {
		t.Fatalf("presence after remove = %v, want ErrWorkerNotFound", err)
	}
}

func TestWaitJoinRequest(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	p, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The request arrives while the page is waiting.
	go func() {
		time.Sleep(10 * time.Millisecond)
		_, _ = s.Join(ctx, p.Code, "Den PC", "10.0.0.2", "")
	}()
	s.WaitEvery = time.Millisecond
	got, err := s.WaitJoinRequest(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Den PC" || got.Address != "10.0.0.2" {
		t.Fatalf("waiting request = %+v", got)
	}
	// A code that runs out ends the wait.
	p2, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := s.WaitJoinRequest(ctx2, p2.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait on an unused code = %v, want the context's end", err)
	}
}

func TestInLAN(t *testing.T) {
	for _, c := range []struct {
		host string
		ok   bool
	}{
		{"127.0.0.1", true}, {"::1", true}, {"10.0.0.2", true}, {"192.168.1.5", true},
		{"172.16.4.4", true}, {"169.254.1.2", true}, {"fd00::1", true}, {"fe80::1", true},
		{"8.8.8.8", false}, {"203.0.113.5", false}, {"not-an-ip", false}, {"", false},
	} {
		if got := InLAN(c.host); got != c.ok {
			t.Errorf("InLAN(%q) = %v, want %v", c.host, got, c.ok)
		}
	}
}

// TestJoinCommandIsWhatTheWorkerTakes: page 10 shows a command verbatim, so the words it prints must
// be the words `syp worker` parses. The CLI calls ParseJoinArgs on exactly this tail.
func TestJoinCommandIsWhatTheWorkerTakes(t *testing.T) {
	command := JoinCommand("192.168.1.10:8484", "4f2a-9c31")
	fields := strings.Fields(command)
	if len(fields) != 5 || fields[0] != "syp" || fields[1] != "worker" {
		t.Fatalf("command = %q", command)
	}
	address, code, work, err := ParseJoinArgs(fields[2:])
	if err != nil {
		t.Fatal(err)
	}
	if address != "192.168.1.10:8484" || code != "4f2a-9c31" || work != "" {
		t.Fatalf("parsed %q, %q, %q", address, code, work)
	}
	// The page's command names no work folder; one may be added to the tail a person runs.
	withWork := []string{fields[2], fields[3], "--work", "/var/tmp/syp-work", fields[4]}
	if _, _, work, err := ParseJoinArgs(withWork); err != nil || work != "/var/tmp/syp-work" {
		t.Fatalf("the work folder = %q, %v; want it parsed", work, err)
	}
	if _, _, _, err := ParseJoinArgs(nil); !errors.Is(err, ErrUsage) {
		t.Fatalf("no arguments = %v, want ErrUsage", err)
	}
	if _, _, _, err := ParseJoinArgs([]string{"--join", "192.168.1.10:8484"}); !errors.Is(err, ErrUsage) {
		t.Fatalf("no code = %v, want ErrUsage", err)
	}
}

func TestJoinAddressUsesThePortItListensOn(t *testing.T) {
	if got := JoinAddress("192.168.1.9:8484"); got != "192.168.1.9:8484" {
		t.Fatalf("a named host = %q", got)
	}
	if got := JoinAddress("[::1]:8484"); got != "[::1]:8484" {
		t.Fatalf("an IPv6 host = %q", got)
	}
	// An unspecified host is replaced by an address this machine has; the port stays.
	got := JoinAddress("0.0.0.0:8484")
	host, port, err := net.SplitHostPort(got)
	if err != nil || port != "8484" || host == "" || host == "0.0.0.0" {
		t.Fatalf("unspecified host = %q (%v)", got, err)
	}
}
