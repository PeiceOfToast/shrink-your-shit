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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// The join limits (L-REM-1), one constant each so a manager can move one without reading the code around it.
const (
	// JoinTTL is how long a join request waits for Allow or Deny, and how long an allowed one's token is kept
	// for its machine's poll.
	JoinTTL = 24 * time.Hour
	// AllowedKeepFor is how long an allowed request keeps its token for the machine's poll, from the Allow. A late Allow
	// must still leave the machine time to collect it.
	AllowedKeepFor = time.Hour
	// JoinMaxWaiting is how many requests may wait at once.
	JoinMaxWaiting = 50
	// JoinRateWindow and JoinRateLimit cap the requests one address may make in the window; a request past the
	// cap is refused as too many tries.
	JoinRateWindow = 15 * time.Minute
	JoinRateLimit  = 10
	// MaxMachineID is the longest machine id a join may carry.
	MaxMachineID = 128
	// OfflineAfter is how long a worker's row says idle rather than offline after its last heartbeat.
	OfflineAfter = 60 * time.Second
	// HeartbeatEvery is how often a joined worker says hello.
	HeartbeatEvery = 10 * time.Second
	// JoinPollEvery is how often the joining machine asks whether it was allowed.
	JoinPollEvery = 2 * time.Second
	// Protocol is the worker wire's number, carried as api=<n> in X-SYP-Worker.
	Protocol = 1
)

// The answers a join can give.
var (
	// ErrTooManyTries is an address that made JoinRateLimit requests inside JoinRateWindow.
	ErrTooManyTries = errors.New("remote: too many join requests from this address")
	// ErrMachineWaiting is a join from a machine whose request is already waiting, from another address.
	ErrMachineWaiting = errors.New("remote: a request from this machine is already waiting")
	// ErrTooManyWaiting is a join while JoinMaxWaiting requests already wait.
	ErrTooManyWaiting = errors.New("remote: too many join requests are waiting")
	// ErrBadName is a name the page cannot show: empty, too long, or with control characters.
	ErrBadName = errors.New("remote: that name can't be used")
	// ErrBadMachine is a machine id that is empty or too long.
	ErrBadMachine = errors.New("remote: that machine id can't be used")
	// ErrJoinNotFound is an unknown join request or a wrong secret; both answer alike.
	ErrJoinNotFound = errors.New("remote: no such join request")
	// ErrJoinExpired is a join request whose JoinTTL ran out.
	ErrJoinExpired = errors.New("remote: the join request has expired")
	// ErrJoinDenied is a request the person denied, or a machine whose request was denied before.
	ErrJoinDenied = errors.New("remote: the join request was denied")
	// ErrRequestAnswered is an Allow or Deny of a request that already has its answer.
	ErrRequestAnswered = errors.New("remote: that join request was already answered")
	// ErrBadToken is a worker token the server does not have.
	ErrBadToken = errors.New("remote: that worker token is not valid")
	// ErrWorkerRemoved is a token of a worker the server removed: its saved credential must be deleted.
	ErrWorkerRemoved = errors.New("remote: this worker was removed by the server")
	// ErrLocalWorker is a remove, or a join's name, that would touch this computer's own worker.
	ErrLocalWorker = errors.New("remote: this computer's worker can't be changed that way")
	// ErrWorkerNotFound is a worker id the server does not have.
	ErrWorkerNotFound = errors.New("remote: no such worker")
)

// Join is a join request the joining machine knows: its id, the secret it polls with, and when the
// request stops waiting.
type Join struct {
	ID        string
	Secret    string
	ExpiresAt time.Time
}

// JoinAsk is what a machine sends when it asks to join: what it calls itself, what it runs on, and the
// encoder families it has. MachineID is random and kept on the machine, so a request from it can be told
// from another's.
type JoinAsk struct {
	Name      string
	Address   string
	Protocol  string
	MachineID string
	OS        string
	Arch      string
	Version   string
	Encoders  []string
}

// Pending is a waiting join request, as page 10 shows it.
type Pending struct {
	ID        string
	Name      string
	Address   string
	OS        string
	Arch      string
	Version   string
	Encoders  []string
	CreatedAt time.Time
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

// Store is the join tables, the tokens and the presence. Now is the clock; a test moves it by hand.
type Store struct {
	db  *store.DB
	Now func() time.Time
}

// Open returns the store over db.
func Open(db *store.DB) *Store { return &Store{db: db} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// sweep drops what has run out, so no table keeps a readable token or a request nobody answered: a pending
// request past its JoinTTL is deleted, and an allowed one's plaintext token is cleared once it has run out.
// Every call that touches these tables sweeps first.
func (s *Store) sweep(ctx context.Context, now time.Time) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM worker_join_requests
			WHERE state = 'pending' AND expires_at <= ?`, now.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET token = ''
			WHERE token <> '' AND expires_at <= ?`, now.Unix())
		return err
	})
}

// Join records a request waiting for the person. It needs no code: a request is refused when its address made
// JoinRateLimit requests in JoinRateWindow, or its machine was denied before. A machine that is already waiting
// reuses its request: the request keeps its id and gets a new secret, so there are never two for one machine.
func (s *Store) Join(ctx context.Context, ask JoinAsk) (Join, error) {
	name := strings.TrimSpace(ask.Name)
	if err := checkName(name); err != nil {
		return Join{}, err
	}
	machine := strings.TrimSpace(ask.MachineID)
	if machine == "" || len(machine) > MaxMachineID {
		return Join{}, ErrBadMachine
	}
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return Join{}, err
	}
	encoders, err := json.Marshal(ask.Encoders)
	if err != nil {
		return Join{}, err
	}
	secret, err := randomToken()
	if err != nil {
		return Join{}, err
	}
	out := Join{Secret: secret}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		// The per-address count and the insert share this transaction, so concurrent joins cannot all pass the count.
		var recent int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM worker_join_requests
			WHERE address = ? AND created_at > ?`, ask.Address, now.Add(-JoinRateWindow).Unix()).Scan(&recent); err != nil {
			return err
		}
		if recent >= JoinRateLimit {
			return ErrTooManyTries
		}
		var denied int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM worker_join_requests
			WHERE machine_id = ? AND state = 'denied'`, machine).Scan(&denied); err != nil {
			return err
		}
		if denied > 0 {
			return ErrJoinDenied
		}
		var pendingID, pendingAddress string
		var pendingExpires int64
		err := tx.QueryRowContext(ctx, `SELECT id, address, expires_at FROM worker_join_requests
			WHERE machine_id = ? AND state = 'pending' AND expires_at > ?`, machine, now.Unix()).
			Scan(&pendingID, &pendingAddress, &pendingExpires)
		if err == nil {
			// The machine id travels in plain text, so it is not a password: only the address that made the request
			// may ask again (a restart). Any other address leaves the row, its name, address and secret, as they are.
			if pendingAddress != ask.Address {
				return ErrMachineWaiting
			}
			out.ID = pendingID
			out.ExpiresAt = time.Unix(pendingExpires, 0).UTC()
			_, err = tx.ExecContext(ctx, `UPDATE worker_join_requests SET secret_hash = ?, name = ?, address = ?,
				protocol = ?, os = ?, arch = ?, version = ?, encoders = ? WHERE id = ?`,
				hashSecret(secret), name, ask.Address, ask.Protocol, ask.OS, ask.Arch, ask.Version, string(encoders), pendingID)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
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
		out.ID = newID()
		out.ExpiresAt = now.Add(JoinTTL)
		_, err = tx.ExecContext(ctx, `INSERT INTO worker_join_requests
			(id, pairing_id, secret_hash, name, address, protocol, state, created_at, expires_at,
			 machine_id, os, arch, version, encoders)
			VALUES (?, '', ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, hashSecret(secret), name, ask.Address, ask.Protocol, now.Unix(), out.ExpiresAt.Unix(),
			machine, ask.OS, ask.Arch, ask.Version, string(encoders))
		return err
	})
	if err != nil {
		return Join{}, err
	}
	return out, nil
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

// Pending lists the requests waiting for the person, newest first. A request depends on no code or pairing:
// it is listed until it is answered or runs out.
func (s *Store) Pending(ctx context.Context) ([]Pending, error) {
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return nil, err
	}
	rows, err := s.db.Read().QueryContext(ctx, `SELECT id, name, address, os, arch, version, encoders, created_at
		FROM worker_join_requests WHERE state = 'pending' AND expires_at > ? ORDER BY created_at DESC, id`, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pending{}
	for rows.Next() {
		var p Pending
		var encoders string
		var created int64
		if err := rows.Scan(&p.ID, &p.Name, &p.Address, &p.OS, &p.Arch, &p.Version, &encoders, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(encoders), &p.Encoders); err != nil {
			return nil, err
		}
		p.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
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
		// The token lives as long as the request, and at least AllowedKeepFor from this Allow.
		keep := now.Add(AllowedKeepFor).Unix()
		if expires > keep {
			keep = expires
		}
		// Claiming the request first means a second Allow, or a Deny racing it, changes nothing.
		res, err := tx.ExecContext(ctx, `UPDATE worker_join_requests SET state = 'allowed', expires_at = ?
			WHERE id = ? AND state = 'pending'`, keep, requestID)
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
		var removed int
		err := s.db.Read().QueryRowContext(ctx, `SELECT 1 FROM removed_worker_tokens WHERE token_hash = ?`,
			hashSecret(token)).Scan(&removed)
		if errors.Is(err, sql.ErrNoRows) {
			return Worker{}, ErrBadToken
		}
		if err != nil {
			return Worker{}, err
		}
		return Worker{}, ErrWorkerRemoved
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

// Remove forgets a worker, online or not. Its tokens go with it, and are remembered as removed so the worker is told so.
func (s *Store) Remove(ctx context.Context, workerID string) error {
	now := s.now()
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var local int
		err := tx.QueryRowContext(ctx, `SELECT local FROM workers WHERE id = ?`, workerID).Scan(&local)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWorkerNotFound
		}
		if err != nil {
			return err
		}
		if local != 0 {
			return ErrLocalWorker
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO removed_worker_tokens (token_hash, worker_id, removed_at)
			SELECT token_hash, worker_id, ? FROM worker_tokens WHERE worker_id = ?`, now.Unix(), workerID); err != nil {
			return err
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
