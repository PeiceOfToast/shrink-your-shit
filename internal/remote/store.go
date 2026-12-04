// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// The pairing limits (L-REM-1), one constant each so a manager can move one without reading the
// code around it.
const (
	// PairingTTL is how long the code on the page works.
	PairingTTL = 10 * time.Minute
	// PairingFailDelay is how long a refused code is held before it is answered.
	PairingFailDelay = 500 * time.Millisecond
	// PairingFailWindow and PairingFailLimit block an address that fails this often in the window.
	PairingFailWindow = 15 * time.Minute
	PairingFailLimit  = 10
	// JoinTTL is how long a join request waits for Allow or Deny.
	JoinTTL = 10 * time.Minute
	// JoinMaxWaiting is how many requests may wait at once.
	JoinMaxWaiting = 50
	// OfflineAfter is how long a worker's row says idle rather than offline after its last heartbeat.
	OfflineAfter = 60 * time.Second
	// HeartbeatEvery is how often a joined worker says hello.
	HeartbeatEvery = 10 * time.Second
	// JoinPollEvery is how often the joining machine asks whether it was allowed.
	JoinPollEvery = 2 * time.Second
	// Protocol is the worker wire's number, carried as api=<n> in X-SYP-Worker.
	Protocol = 1
)

// The answers a pairing can give.
var (
	// ErrBadCode is a code that is not one of the live pairings. It answers the same for a code
	// that never existed and one that has expired.
	ErrBadCode = errors.New("remote: the code isn't right, or it has expired")
	// ErrTooManyTries is an address that failed PairingFailLimit times inside PairingFailWindow.
	ErrTooManyTries = errors.New("remote: too many wrong codes from this address")
	// ErrTooManyWaiting is a join while JoinMaxWaiting requests already wait.
	ErrTooManyWaiting = errors.New("remote: too many join requests are waiting")
	// ErrBadName is a name the page cannot show: empty, too long, or with control characters.
	ErrBadName = errors.New("remote: that name can't be used")
	// ErrJoinNotFound is an unknown join request or a wrong secret; both answer alike.
	ErrJoinNotFound = errors.New("remote: no such join request")
	// ErrJoinExpired is a join request whose JoinTTL ran out.
	ErrJoinExpired = errors.New("remote: the join request has expired")
	// ErrJoinDenied is a request the person denied.
	ErrJoinDenied = errors.New("remote: the join request was denied")
	// ErrRequestAnswered is an Allow or Deny of a request that already has its answer.
	ErrRequestAnswered = errors.New("remote: that join request was already answered")
	// ErrPairingExpired is a page waiting for a join on a code that ran out.
	ErrPairingExpired = errors.New("remote: the pairing code has expired")
	// ErrBadToken is a worker token the server does not have.
	ErrBadToken = errors.New("remote: that worker token is not valid")
	// ErrOnline is a remove of a worker that is still heartbeating.
	ErrOnline = errors.New("remote: the worker is online")
	// ErrLocalWorker is a remove, or a join's name, that would touch this computer's own worker.
	ErrLocalWorker = errors.New("remote: this computer's worker can't be changed that way")
	// ErrWorkerNotFound is a worker id the server does not have.
	ErrWorkerNotFound = errors.New("remote: no such worker")
)

// Pairing is a code the page shows and the other machine types.
type Pairing struct {
	ID        string
	Code      string
	ExpiresAt time.Time
}

// Join is a join request the joining machine knows: its id, the secret it polls with, and when the
// request stops waiting.
type Join struct {
	ID        string
	Secret    string
	ExpiresAt time.Time
}

// Pending is a waiting join request, as page 10 shows it.
type Pending struct {
	ID      string
	Name    string
	Address string
}

// Answer is what the joining machine's poll learns. State is "pending" or "allowed"; an allowed one
// carries the worker's id and name and its token.
type Answer struct {
	State    string
	WorkerID string
	Name     string
	Token    string
}

// Worker is a paired machine as the presence check reads it.
type Worker struct {
	ID       string
	Name     string
	Protocol string
	// LastSeen is the worker's last hello; zero means it has not said hello yet.
	LastSeen time.Time
}

// Store is the pairing tables, the tokens and the presence. Now and Sleep are the clock and the wait;
// a test moves them by hand. WaitEvery is how often a page's wait asks again.
type Store struct {
	db        *store.DB
	Now       func() time.Time
	Sleep     func(time.Duration)
	WaitEvery time.Duration
}

// Open returns the store over db.
func Open(db *store.DB) *Store { return &Store{db: db} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) sleep(d time.Duration) {
	if s.Sleep != nil {
		s.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (s *Store) waitEvery() time.Duration {
	if s.WaitEvery > 0 {
		return s.WaitEvery
	}
	return PairingFailDelay
}

// sweep drops what has run out, so no table keeps a dead code or a readable token: a pairing past its
// time, the plaintext token of a join request past its time (a machine that never polls must not
// leave one behind), and refusals older than the window. Every call that touches these tables sweeps
// first, so nothing dead waits for a worker that may never come.
func (s *Store) sweep(ctx context.Context, now time.Time) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM worker_pairings WHERE expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET token = ''
			WHERE token <> '' AND expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM worker_pairing_tries WHERE at <= ?`,
			now.Add(-PairingFailWindow).Unix())
		return err
	})
}

// CreatePairing makes a code that works for PairingTTL.
func (s *Store) CreatePairing(ctx context.Context) (Pairing, error) {
	code, err := randomCode()
	if err != nil {
		return Pairing{}, err
	}
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return Pairing{}, err
	}
	p := Pairing{ID: newID(), Code: code, ExpiresAt: now.Add(PairingTTL)}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO worker_pairings(id, code_hash, created_at, expires_at)
			VALUES (?, ?, ?, ?)`, p.ID, hashSecret(code), now.Unix(), p.ExpiresAt.Unix())
		return err
	})
	if err != nil {
		return Pairing{}, err
	}
	return p, nil
}

// Join checks code and records a request waiting for the person. The code is single use: the first
// request takes it, and a second join with the same code is a wrong code in every way. A wrong or
// expired code waits PairingFailDelay before it answers; PairingFailLimit of them from one address in
// PairingFailWindow refuse every attempt from then on.
func (s *Store) Join(ctx context.Context, code, name, address, protocol string) (Join, error) {
	name = strings.TrimSpace(name)
	if err := checkName(name); err != nil {
		return Join{}, err
	}
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return Join{}, err
	}
	blocked, err := s.blocked(ctx, address, now)
	if err != nil {
		return Join{}, err
	}
	if blocked {
		return Join{}, ErrTooManyTries
	}
	code = strings.ToLower(strings.TrimSpace(code))
	have := hashSecret(code)
	var out Join
	var matched bool
	var pairingID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		// Every live pairing is compared, in constant time, so a code that is nearly right takes as
		// long as one that is not right at all.
		rows, err := tx.QueryContext(ctx, `SELECT id, code_hash FROM worker_pairings WHERE expires_at > ?`, now.Unix())
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, stored string
			if err := rows.Scan(&id, &stored); err != nil {
				rows.Close()
				return err
			}
			if subtle.ConstantTimeCompare([]byte(have), []byte(stored)) == 1 {
				matched = true
				pairingID = id
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if !matched {
			_, err := tx.ExecContext(ctx, `INSERT INTO worker_pairing_tries(address, at) VALUES (?, ?)`,
				address, now.Unix())
			return err
		}
		var waiting int
		if err := tx.QueryRowContext(ctx,
			`SELECT count(*) FROM worker_join_requests WHERE state = 'pending' AND expires_at > ?`,
			now.Unix()).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= JoinMaxWaiting {
			return ErrTooManyWaiting
		}
		secret, err := randomToken()
		if err != nil {
			return err
		}
		out = Join{ID: newID(), Secret: secret, ExpiresAt: now.Add(JoinTTL)}
		if _, err := tx.ExecContext(ctx, `INSERT INTO worker_join_requests
			(id, pairing_id, secret_hash, name, address, protocol, state, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
			out.ID, pairingID, hashSecret(secret), name, address, protocol, now.Unix(), out.ExpiresAt.Unix()); err != nil {
			return err
		}
		// The code goes with the request that used it: a second join with it matches no live pairing
		// and answers exactly like any wrong code. Same transaction, so a failed join leaves it live.
		_, err = tx.ExecContext(ctx, `DELETE FROM worker_pairings WHERE id = ?`, pairingID)
		return err
	})
	if err != nil {
		return Join{}, err
	}
	if !matched {
		s.sleep(PairingFailDelay)
		return Join{}, ErrBadCode
	}
	return out, nil
}

// blocked says whether address failed too often inside the window.
func (s *Store) blocked(ctx context.Context, address string, now time.Time) (bool, error) {
	var n int
	err := s.db.Read().QueryRowContext(ctx,
		`SELECT count(*) FROM worker_pairing_tries WHERE address = ? AND at > ?`,
		address, now.Add(-PairingFailWindow).Unix()).Scan(&n)
	if err != nil {
		return false, err
	}
	return n >= PairingFailLimit, nil
}

// Poll is the joining machine asking where its request stands. An unknown id and a wrong secret
// answer the same, so a stranger learns nothing about which requests exist.
func (s *Store) Poll(ctx context.Context, id, secret string) (Answer, error) {
	var stored, state, workerID, name, token string
	var expires int64
	// The name an allowed machine learns is the server's Worker-NNN, read from its worker row.
	err := s.db.Read().QueryRowContext(ctx, `SELECT secret_hash, state, COALESCE(worker_id, ''),
		COALESCE((SELECT name FROM workers WHERE id = worker_join_requests.worker_id), ''),
		token, expires_at FROM worker_join_requests WHERE id = ?`, id).Scan(&stored, &state, &workerID, &name, &token, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Answer{}, ErrJoinNotFound
	}
	if err != nil {
		return Answer{}, err
	}
	if subtle.ConstantTimeCompare([]byte(hashSecret(secret)), []byte(stored)) != 1 {
		return Answer{}, ErrJoinNotFound
	}
	// Past its time a request answers nothing, whatever state it is in: the token an allowed one may
	// still hold has run out with it.
	if s.now().Unix() >= expires {
		return Answer{}, ErrJoinExpired
	}
	switch state {
	case "denied":
		return Answer{}, ErrJoinDenied
	case "allowed":
		return Answer{State: "allowed", WorkerID: workerID, Name: name, Token: token}, nil
	}
	return Answer{State: "pending"}, nil
}

// Pending lists the requests waiting for the person, newest first.
func (s *Store) Pending(ctx context.Context) ([]Pending, error) {
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return nil, err
	}
	rows, err := s.db.Read().QueryContext(ctx, `SELECT id, name, address FROM worker_join_requests
		WHERE state = 'pending' AND expires_at > ? ORDER BY created_at DESC, id`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pending{}
	for rows.Next() {
		var p Pending
		if err := rows.Scan(&p.ID, &p.Name, &p.Address); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// WaitJoinRequest holds until a request for the pairing waits or the code runs out. The page calls
// it once and shows the request when it arrives.
func (s *Store) WaitJoinRequest(ctx context.Context, pairingID string) (Pending, error) {
	if err := s.sweep(ctx, s.now()); err != nil {
		return Pending{}, err
	}
	for {
		p, err := s.waitingRequest(ctx, pairingID)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Pending{}, err
		}
		var expires int64
		err = s.db.Read().QueryRowContext(ctx, `SELECT expires_at FROM worker_pairings WHERE id = ?`, pairingID).Scan(&expires)
		if errors.Is(err, sql.ErrNoRows) {
			// The code is single use, so a request that arrived since the query above took it away:
			// ask once more before calling the wait over.
			if p, err := s.waitingRequest(ctx, pairingID); err == nil {
				return p, nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return Pending{}, err
			}
			return Pending{}, ErrPairingExpired
		}
		if err != nil {
			return Pending{}, err
		}
		if s.now().Unix() >= expires {
			return Pending{}, ErrPairingExpired
		}
		select {
		case <-ctx.Done():
			return Pending{}, ctx.Err()
		case <-time.After(s.waitEvery()):
		}
	}
}

// waitingRequest is the oldest request the pairing made that still waits for the person.
func (s *Store) waitingRequest(ctx context.Context, pairingID string) (Pending, error) {
	var p Pending
	err := s.db.Read().QueryRowContext(ctx, `SELECT id, name, address FROM worker_join_requests
		WHERE pairing_id = ? AND state = 'pending' AND expires_at > ?
		ORDER BY created_at, id LIMIT 1`, pairingID, s.now().Unix()).Scan(&p.ID, &p.Name, &p.Address)
	return p, err
}

// Allow makes the request's worker real under the next Worker-NNN, keeping the joining machine's
// hostname beside it. It always adds a worker: a join never replaces or revokes another one, and a
// machine that joins again gets a new number, which the person removes by hand. The request's worker
// gets a fresh token, kept here only as a hash; the plaintext waits on the request for the machine's poll.
func (s *Store) Allow(ctx context.Context, requestID string) (string, error) {
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return "", err
	}
	var workerID string
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var hostname, address, protocol string
		var expires int64
		err := tx.QueryRowContext(ctx, `SELECT name, address, protocol, expires_at FROM worker_join_requests
			WHERE id = ? AND state = 'pending'`, requestID).Scan(&hostname, &address, &protocol, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRequestAnswered
		}
		if err != nil {
			return err
		}
		if now.Unix() >= expires {
			return ErrJoinExpired
		}
		// Claiming the request first means a second Allow, or a Deny racing it, changes nothing.
		res, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET state = 'allowed'
			WHERE id = ? AND state = 'pending'`, requestID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return ErrRequestAnswered
		}
		// Every allow is a new worker under the next Worker-NNN. No existing row is looked up, so a join
		// can never reuse, revoke or take over another paired worker, even one with the same hostname.
		name, err := nextWorkerName(tx)
		if err != nil {
			return err
		}
		workerID = newID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO workers
			(id, name, hostname, address, local, slots, gpu_slots, last_seen, protocol)
			VALUES (?, ?, ?, ?, 0, 1, 0, NULL, ?)`, workerID, name, hostname, address, protocol); err != nil {
			return err
		}
		token, err := randomToken()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO worker_tokens(token_hash, worker_id, created_at)
			VALUES (?, ?, ?)`, hashSecret(token), workerID, now.Unix()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE worker_join_requests SET worker_id = ?, token = ? WHERE id = ?`,
			workerID, token, requestID)
		return err
	})
	if err != nil {
		return "", err
	}
	return workerID, nil
}

// Deny says no to a waiting request; its machine's poll learns it was denied.
func (s *Store) Deny(ctx context.Context, requestID string) error {
	if err := s.sweep(ctx, s.now()); err != nil {
		return err
	}
	var changed int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET state = 'denied'
			WHERE id = ? AND state = 'pending'`, requestID)
		if err != nil {
			return err
		}
		changed, err = res.RowsAffected()
		return err
	})
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrRequestAnswered
	}
	return nil
}

// Hello is a worker's heartbeat: the token names it, and the time and protocol are kept. The first
// hello clears the plaintext token the pairing left on the request.
func (s *Store) Hello(ctx context.Context, token, protocol string) (Worker, error) {
	now := s.now()
	var w Worker
	var last sql.NullInt64
	err := s.db.Read().QueryRowContext(ctx, `SELECT w.id, w.name, w.protocol, w.last_seen
		FROM worker_tokens t JOIN workers w ON w.id = t.worker_id WHERE t.token_hash = ?`,
		hashSecret(token)).Scan(&w.ID, &w.Name, &w.Protocol, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return Worker{}, ErrBadToken
	}
	if err != nil {
		return Worker{}, err
	}
	if err := s.sweep(ctx, now); err != nil {
		return Worker{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE workers SET last_seen = ?, protocol = ? WHERE id = ?`,
			now.Unix(), protocol, w.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET token = '' WHERE worker_id = ?`, w.ID)
		return err
	})
	if err != nil {
		return Worker{}, err
	}
	w.Protocol = protocol
	w.LastSeen = now
	return w, nil
}

// Presence is when the worker last said hello; ok is false before its first one.
func (s *Store) Presence(ctx context.Context, workerID string) (time.Time, bool, error) {
	var last sql.NullInt64
	err := s.db.Read().QueryRowContext(ctx, `SELECT last_seen FROM workers WHERE id = ?`, workerID).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, ErrWorkerNotFound
	}
	if err != nil {
		return time.Time{}, false, err
	}
	if !last.Valid {
		return time.Time{}, false, nil
	}
	return time.Unix(last.Int64, 0), true, nil
}

// Build is the X-SYP-Worker line the worker's last hello carried, "<version>; api=<n>"; "" before its first one.
func (s *Store) Build(ctx context.Context, workerID string) (string, error) {
	var line sql.NullString
	err := s.db.Read().QueryRowContext(ctx, `SELECT protocol FROM workers WHERE id = ?`, workerID).Scan(&line)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrWorkerNotFound
	}
	if err != nil {
		return "", err
	}
	return line.String, nil
}

// Remove forgets a worker that is not heartbeating. Its tokens go with it.
func (s *Store) Remove(ctx context.Context, workerID string) error {
	now := s.now()
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var local int
		var last sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT local, last_seen FROM workers WHERE id = ?`, workerID).Scan(&local, &last)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWorkerNotFound
		}
		if err != nil {
			return err
		}
		if local != 0 {
			return ErrLocalWorker
		}
		if last.Valid && now.Sub(time.Unix(last.Int64, 0)) <= OfflineAfter {
			return ErrOnline
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM worker_tokens WHERE worker_id = ?`, workerID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM workers WHERE id = ?`, workerID)
		return err
	})
}

// checkName refuses a name page 10 and the log cannot show.
func checkName(name string) error {
	if name == "" || len([]rune(name)) > 64 {
		return ErrBadName
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return ErrBadName
		}
	}
	return nil
}

// newID is a random 16-hex id for a pairing, a request or a worker.
func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("remote: no random id: %v", err))
	}
	return hex.EncodeToString(b)
}

// randomCode is the code the person types: eight letters and digits in two groups, like 4f2a-9c31.
func randomCode() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	h := hex.EncodeToString(b)
	return h[:4] + "-" + h[4:], nil
}

// randomToken is 32 random bytes as text: a join secret or a worker token.
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashSecret is what the database keeps of a code, a secret or a token.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
