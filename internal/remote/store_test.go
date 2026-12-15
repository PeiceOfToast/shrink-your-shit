package remote

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// testClock is moved by hand.
type testClock struct {
	mu  sync.Mutex
	now time.Time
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

// newTestStore opens the real database with the worker and join migrations, wired to a hand clock.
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
	return s, db, c
}

// askFrom is a join from a machine named name at address; its machine id follows from both.
func askFrom(name, address string) JoinAsk {
	return JoinAsk{Name: name, Address: address, Protocol: "test; api=1", MachineID: name + "@" + address,
		OS: "linux", Arch: "amd64", Version: "test", Encoders: []string{"cpu"}}
}

func joinPair(t *testing.T, s *Store, name, address string) Join {
	t.Helper()
	j, err := s.Join(context.Background(), askFrom(name, address))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// TestJoinNeedsNoCode: a machine asks to join with nothing but what it is; the request is pending with those fields,
// and the list the page reads shows them.
func TestJoinNeedsNoCode(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	ask := JoinAsk{Name: "Den PC", Address: "10.0.0.2", Protocol: "test; api=1", MachineID: "m-den",
		OS: "linux", Arch: "amd64", Version: "1.4.0", Encoders: []string{"qsv", "cpu"}}
	j, err := s.Join(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	var machine, osName, arch, version, encoders string
	if err := db.Read().QueryRow(`SELECT machine_id, os, arch, version, encoders FROM worker_join_requests WHERE id = ?`,
		j.ID).Scan(&machine, &osName, &arch, &version, &encoders); err != nil {
		t.Fatal(err)
	}
	if machine != "m-den" || osName != "linux" || arch != "amd64" || version != "1.4.0" || encoders != `["qsv","cpu"]` {
		t.Fatalf("stored %q %q %q %q %q", machine, osName, arch, version, encoders)
	}
	list, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != j.ID || list[0].Name != "Den PC" || list[0].OS != "linux" ||
		len(list[0].Encoders) != 2 || list[0].Encoders[0] != "qsv" {
		t.Fatalf("pending = %+v", list)
	}
}

func TestJoinNeedsAMachineID(t *testing.T) {
	s, _, _ := newTestStore(t)
	ask := askFrom("Den PC", "10.0.0.2")
	ask.MachineID = "  "
	if _, err := s.Join(context.Background(), ask); !errors.Is(err, ErrBadMachine) {
		t.Fatalf("join without a machine id = %v, want ErrBadMachine", err)
	}
}

// A machine that was denied is denied at once on any later request: the person's no stays no.
func TestDeniedMachineIsRefusedAtOnce(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	j := joinPair(t, s, "Den PC", "10.0.0.2")
	if err := s.Deny(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Join(ctx, askFrom("Den PC", "10.0.0.2")); !errors.Is(err, ErrJoinDenied) {
		t.Fatalf("the denied machine's second request = %v, want ErrJoinDenied", err)
	}
	// Another machine is not refused for it.
	if _, err := s.Join(ctx, askFrom("Shed", "10.0.0.3")); err != nil {
		t.Fatalf("another machine = %v", err)
	}
}

// A machine that asks again while its request waits reuses that request: one row, the same id, and the newest
// secret is the one that polls.
func TestAMachineWaitingTwiceHasOneRequest(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	first := joinPair(t, s, "Den PC", "10.0.0.2")
	second := joinPair(t, s, "Den PC", "10.0.0.2")
	if second.ID != first.ID {
		t.Fatalf("the second request is %s, want the waiting one %s", second.ID, first.ID)
	}
	var rows int
	if err := db.Read().QueryRow(`SELECT count(*) FROM worker_join_requests WHERE state = 'pending'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("pending rows = %d, want 1", rows)
	}
	if _, err := s.Poll(ctx, first.ID, first.Secret); !errors.Is(err, ErrJoinNotFound) {
		t.Fatalf("the old secret = %v, want ErrJoinNotFound", err)
	}
	if a, err := s.Poll(ctx, second.ID, second.Secret); err != nil || a.State != "pending" {
		t.Fatalf("the new secret = %+v, %v", a, err)
	}
}

// JoinRateLimit requests from one address inside JoinRateWindow are the most it may make: the next is refused, a
// different address is not held back, and the window's end lets it ask again.
func TestJoinRateLimitIsPerAddress(t *testing.T) {
	s, _, c := newTestStore(t)
	ctx := context.Background()
	for i := range JoinRateLimit {
		if _, err := s.Join(ctx, askFrom("Machine "+strconv.Itoa(i), "10.0.0.2")); err != nil {
			t.Fatalf("request %d = %v", i+1, err)
		}
	}
	if _, err := s.Join(ctx, askFrom("One more", "10.0.0.2")); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("request past the limit = %v, want ErrTooManyTries", err)
	}
	if _, err := s.Join(ctx, askFrom("Elsewhere", "10.0.0.3")); err != nil {
		t.Fatalf("another address = %v", err)
	}
	c.Advance(JoinRateWindow)
	if _, err := s.Join(ctx, askFrom("After the window", "10.0.0.2")); err != nil {
		t.Fatalf("after the window = %v", err)
	}
}

// A request nobody answers is swept once its JoinTTL has run out: it leaves the table and the list.
func TestPendingRequestsAreSweptAfterTheirTTL(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	j := joinPair(t, s, "Den PC", "10.0.0.2")
	c.Advance(JoinTTL)
	list, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("pending after the TTL = %+v, want none", list)
	}
	var rows int
	if err := db.Read().QueryRow(`SELECT count(*) FROM worker_join_requests WHERE id = ?`, j.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("the request is still in the table")
	}
}

// Pending requests depend on no code or pairing: with two waiting, allowing one leaves the other listed, and it can
// still be allowed.
func TestPendingDoesNotDependOnAnotherRequest(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	a := joinPair(t, s, "Den PC", "10.0.0.2")
	b := joinPair(t, s, "Shed", "10.0.0.3")
	if _, err := s.Allow(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	list, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("pending after allowing one = %+v, want the other", list)
	}
	if _, err := s.Allow(ctx, b.ID); err != nil {
		t.Fatalf("allowing the other = %v", err)
	}
}

func TestWrongSecretLearnsNothing(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	j := joinPair(t, s, "Den PC", "10.0.0.2")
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
	j := joinPair(t, s, "Den PC", "10.0.0.2")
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
	j := joinPair(t, s, "Den PC", "10.0.0.2")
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
	j := joinPair(t, s, "Den PC", "10.0.0.2")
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
	j := joinPair(t, s, host, address)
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

	j := joinPair(t, s, "Den PC", "10.0.0.2")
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

	j = joinPair(t, s, "Den PC", "10.0.0.2")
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
	// An online worker is removable too; its token is then refused as removed, not as unknown.
	if err := s.Remove(ctx, a.WorkerID); err != nil {
		t.Fatalf("remove online: %v", err)
	}
	if _, err := s.Hello(ctx, a.Token, "1.2; api=1"); !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("hello after remove = %v, want ErrWorkerRemoved", err)
	}
	if _, err := s.Hello(ctx, "never-issued", "1.2; api=1"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("unknown token = %v, want ErrBadToken", err)
	}
	if _, _, err := s.Presence(ctx, a.WorkerID); !errors.Is(err, ErrWorkerNotFound) {
		t.Fatalf("presence after remove = %v, want ErrWorkerNotFound", err)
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

// TestJoinCommandIsTheWorkerInstaller: the page shows the one line that installs this build as a worker and joins the
// address, the same published installer the server one-liner uses. `syp worker` still takes --join itself.
func TestJoinCommandIsTheWorkerInstaller(t *testing.T) {
	want := `if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s" sh --worker 192.168.1.10:8484`
	if command := JoinCommand("192.168.1.10:8484"); command != want {
		t.Fatalf("command = %q, want %q", command, want)
	}
	if address, work, err := ParseJoinArgs([]string{"--join", "192.168.1.10:8484"}); err != nil || address != "192.168.1.10:8484" || work != "" {
		t.Fatalf("parsed %q, %q, %v", address, work, err)
	}
	if _, work, err := ParseJoinArgs([]string{"--join", "192.168.1.10:8484", "--work", "/var/tmp/syp-work"}); err != nil || work != "/var/tmp/syp-work" {
		t.Fatalf("the work folder = %q, %v; want it parsed", work, err)
	}
	if address, _, err := ParseJoinArgs(nil); err != nil || address != "" {
		t.Fatalf("no arguments = %q, %v; want a resume with no address", address, err)
	}
	if _, _, err := ParseJoinArgs([]string{"--join", "192.168.1.10:8484", "4f2a-9c31"}); !errors.Is(err, ErrUsage) {
		t.Fatalf("a leftover code = %v, want ErrUsage", err)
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

// TestJoinCommandRefusesAnythingButHostPort: the line runs as root on the other machine, so an address that is not a
// plain host:port gets no line at all, rather than text the person would copy.
func TestJoinCommandRefusesAnythingButHostPort(t *testing.T) {
	for _, bad := range []string{"", ":8484", "10.0.0.1", "10.0.0.1:", "1:2:3", "10.0.0.1:8484;id", "$(id):8484", "a b:8484", "10.0.0.1:8484\nrm -rf /", "[::1]:8484", "-x:1", "10.0.0.1:80a", "10.0.0.1:8484:1"} {
		if command := JoinCommand(bad); command != "" {
			t.Fatalf("JoinCommand(%q) = %q, want no line", bad, command)
		}
	}
	for _, good := range []string{"nas.lan:8484", "192.168.1.10:8484", "a-b_c.d:1"} {
		if JoinCommand(good) == "" {
			t.Fatalf("JoinCommand(%q) has no line; a plain host:port must get one", good)
		}
	}
}

// TestJoinCommandFollowsTheReleaseInstaller: a release build sets InstallerURL to its own release (the release workflow's
// -ldflags -X), and the worker line a server shows must then fetch that release's installer, not the rolling one.
func TestJoinCommandFollowsTheReleaseInstaller(t *testing.T) {
	saved := InstallerURL
	t.Cleanup(func() { InstallerURL = saved })
	InstallerURL = "https://github.com/PeiceOfToast/shrink-your-shit/releases/download/v0.1.0/install.sh"
	command := JoinCommand("192.168.1.10:8484")
	if !strings.Contains(command, "s=$(get_syp "+InstallerURL+")") || strings.Contains(command, "/download/rebuild/") {
		t.Fatalf("command = %q, want it to fetch %s", command, InstallerURL)
	}
}
