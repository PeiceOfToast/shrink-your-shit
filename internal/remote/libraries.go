// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The libraries a paired machine takes, and the folder test each one carries (page 10, remote
// workers PR 2). The server writes a probe file in its own view of the folder and the worker proves
// it sees it there and, for read_write, writes one of its own; the worker's heartbeat carries the
// probe out and its answer comes back on the wire.

// The states a folder test can be in, as types.ts names them.
const (
	TestUntested = "untested"
	TestPending  = "pending"
	TestOK       = "ok"
	TestFailed   = "failed"
)

// The two things a worker may do in a folder it takes.
const (
	ModeRead      = "read"
	ModeReadWrite = "read_write"
)

// PathTestTimeout is how long a test may wait for the worker's answer before it ends failed. A
// worker says hello every HeartbeatEvery, so an online one is asked several times inside it.
const PathTestTimeout = 60 * time.Second

// ErrNoMapping is a test of a library this worker does not take.
var ErrNoMapping = errors.New("remote: this worker does not take that library")

// InvalidLibrary is a PATCH entry the page explains: the field it belongs to and the sentence.
type InvalidLibrary struct {
	Field   string
	Message string
}

func (e InvalidLibrary) Error() string { return e.Field + ": " + e.Message }

// WorkerLibrary is one library a paired machine takes, as the worker page shows it.
type WorkerLibrary struct {
	LibraryID  int64
	Name       string
	ServerPath string
	WorkerPath string
	Mode       string
	Test       PathTest
}

// PathTest is where a folder test stands. At is when it started (pending) or ended; zero while untested.
type PathTest struct {
	State   string
	At      time.Time
	Message string
}

// Usable is whether the claim path takes work from this library: a library with no folder of its own on the machine
// (its files come over the wire) needs no folder test, and one with a folder counts only once its test passed.
func (l WorkerLibrary) Usable() bool {
	return l.WorkerPath == "" || l.Test.State == TestOK
}

// NewLibrary is a library the worker's page shows as not taken yet.
type NewLibrary struct {
	LibraryID int64
	Name      string
}

// WantedLibrary is one entry of PATCH {libraries}: the library and the folder it is at on the worker.
type WantedLibrary struct {
	LibraryID  int64
	WorkerPath string
	Mode       string
}

// Probe is one folder test in flight: the folders it compares and what the worker must do.
type Probe struct {
	WorkerID   string
	LibraryID  int64
	ID         string
	ServerPath string
	WorkerPath string
	Write      bool
	StartedAt  time.Time
}

// ProbePrefix is the file a test leaves in a folder: ProbePrefix+probe id on the server's side, and
// ProbePrefix+id+WriteSuffix the worker writes for a read_write mapping. Both are removed when the
// test ends.
const (
	ProbePrefix = ".syp-pathtest-"
	WriteSuffix = "-w"
)

// ProbeName is the server's file for a probe, and WriteName the one the worker writes.
func ProbeName(id string) string      { return ProbePrefix + id }
func ProbeWriteName(id string) string { return ProbePrefix + id + WriteSuffix }

// ProbeContent is what a marker file says. Only its presence matters; it is never read.
const ProbeContent = "shrink-your-shit path test\n"

// AllLibraries is every paired machine's libraries keyed by worker, in one pass, so a worker list reads them once
// rather than once per row. It joins libraries, as the claim's own read does, so a mapping row left behind by a
// deleted library is not counted as one the machine can take. Only the fields WorkerLibrary.Usable reads are set.
func (s *Store) AllLibraries(ctx context.Context) (map[string][]WorkerLibrary, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT wl.worker_id, wl.worker_path, wl.test_state
		FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]WorkerLibrary{}
	for rows.Next() {
		var id string
		var l WorkerLibrary
		if err := rows.Scan(&id, &l.WorkerPath, &l.Test.State); err != nil {
			return nil, err
		}
		out[id] = append(out[id], l)
	}
	return out, rows.Err()
}

// Libraries is what a worker takes, oldest library first.
func (s *Store) Libraries(ctx context.Context, workerID string) ([]WorkerLibrary, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT wl.library_id, l.name, l.path, wl.worker_path,
			wl.mode, wl.test_state, wl.tested_at, wl.test_message
		FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id
		WHERE wl.worker_id = ? ORDER BY wl.library_id`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkerLibrary
	for rows.Next() {
		var w WorkerLibrary
		var at sql.NullInt64
		if err := rows.Scan(&w.LibraryID, &w.Name, &w.ServerPath, &w.WorkerPath, &w.Mode,
			&w.Test.State, &at, &w.Test.Message); err != nil {
			return nil, err
		}
		if at.Valid {
			w.Test.At = time.Unix(at.Int64, 0).UTC()
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// NewLibraries is the libraries the worker's page has not shown yet: everything it does not take and
// has not seen. Saving a list marks every current library seen, so the list's own save clears it and
// only a library added afterwards is new.
func (s *Store) NewLibraries(ctx context.Context, workerID string) ([]NewLibrary, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT l.id, l.name FROM libraries l
		WHERE l.id NOT IN (SELECT library_id FROM worker_libraries WHERE worker_id = ?)
			AND l.id NOT IN (SELECT library_id FROM worker_library_seen WHERE worker_id = ?)
		ORDER BY l.id`, workerID, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NewLibrary
	for rows.Next() {
		var l NewLibrary
		if err := rows.Scan(&l.LibraryID, &l.Name); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// NoFolderMessage is the sentence a library with no folder on its worker shows: nothing to test, its files go by
// transfer. Saving such a mapping stores it, and a test asked for it ends with it; both read this one constant.
const NoFolderMessage = "No folder is set for this worker, so there is nothing to test: its files go by transfer."

// SaveLibraries replaces the worker's list with wanted, as PATCH {libraries} does. A library whose
// folder and mode did not change keeps its test: the same mapping was proven. Any other change, and
// every new entry, goes back to untested. Saving also marks the list seen, so newLibraries empties.
func (s *Store) SaveLibraries(ctx context.Context, workerID string, wanted []WantedLibrary) error {
	seen := make(map[int64]bool, len(wanted))
	for i, w := range wanted {
		if seen[w.LibraryID] {
			return InvalidLibrary{Field: fmt.Sprintf("libraries[%d].libraryId", i), Message: "That library is on the list twice."}
		}
		seen[w.LibraryID] = true
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		for i, w := range wanted {
			var found int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM libraries WHERE id = ?`, w.LibraryID).Scan(&found); err != nil {
				return err
			}
			if found == 0 {
				return InvalidLibrary{Field: fmt.Sprintf("libraries[%d].libraryId", i), Message: "That library doesn't exist."}
			}
		}
		// What is not on the new list is not taken any more.
		del := `DELETE FROM worker_libraries WHERE worker_id = ?`
		args := []any{workerID}
		if len(wanted) > 0 {
			marks := make([]string, len(wanted))
			for i, w := range wanted {
				marks[i] = "?"
				args = append(args, w.LibraryID)
			}
			del += ` AND library_id NOT IN (` + strings.Join(marks, ", ") + `)`
		}
		if _, err := tx.ExecContext(ctx, del, args...); err != nil {
			return err
		}
		for _, w := range wanted {
			var path, mode string
			err := tx.QueryRowContext(ctx, `SELECT worker_path, mode FROM worker_libraries
				WHERE worker_id = ? AND library_id = ?`, workerID, w.LibraryID).Scan(&path, &mode)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if _, err := tx.ExecContext(ctx, `INSERT INTO worker_libraries(worker_id, library_id, worker_path, mode, test_state, test_message)
					VALUES (?, ?, ?, ?, ?, ?)`, workerID, w.LibraryID, w.WorkerPath, w.Mode, TestUntested, untestedMessage(w.WorkerPath)); err != nil {
					return err
				}
			case err != nil:
				return err
			case path == w.WorkerPath && mode == w.Mode:
				// The mapping is the one that was tested: keep the test, and a probe in flight with it.
			default:
				if _, err := tx.ExecContext(ctx, `UPDATE worker_libraries SET worker_path = ?, mode = ?,
					test_state = 'untested', tested_at = NULL, test_message = ?, probe_id = ''
					WHERE worker_id = ? AND library_id = ?`, w.WorkerPath, w.Mode, untestedMessage(w.WorkerPath), workerID, w.LibraryID); err != nil {
					return err
				}
			}
		}
		// Saving the list is what makes today's libraries no longer new.
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO worker_library_seen(worker_id, library_id)
			SELECT ?, id FROM libraries`, workerID)
		return err
	})
}

// StartTest makes a probe for one of the worker's libraries and marks the test pending. The page writes
// the server's probe file; the worker is told on its next hello.
func (s *Store) StartTest(ctx context.Context, workerID string, libraryID int64, now time.Time) (Probe, error) {
	p := Probe{WorkerID: workerID, LibraryID: libraryID, ID: newID(), StartedAt: now}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var mode string
		err := tx.QueryRowContext(ctx, `SELECT wl.worker_path, wl.mode, l.path
			FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id
			WHERE wl.worker_id = ? AND wl.library_id = ?`, workerID, libraryID).
			Scan(&p.WorkerPath, &mode, &p.ServerPath)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoMapping
		}
		if err != nil {
			return err
		}
		p.Write = mode == ModeReadWrite
		_, err = tx.ExecContext(ctx, `UPDATE worker_libraries SET test_state = 'pending', tested_at = ?,
			test_message = '', probe_id = ? WHERE worker_id = ? AND library_id = ?`,
			now.Unix(), p.ID, workerID, libraryID)
		return err
	})
	if err != nil {
		return Probe{}, err
	}
	return p, nil
}

// ProbeByID is a test still waiting for its answer. ok is false when it already ended: a timed-out
// test, or an answer that arrived twice.
func (s *Store) ProbeByID(ctx context.Context, workerID, probeID string) (Probe, bool, error) {
	p := Probe{WorkerID: workerID, ID: probeID}
	var mode string
	var at sql.NullInt64
	err := s.db.Read().QueryRowContext(ctx, `SELECT wl.library_id, wl.worker_path, wl.mode, l.path, wl.tested_at
		FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id
		WHERE wl.worker_id = ? AND wl.probe_id = ? AND wl.test_state = 'pending'`, workerID, probeID).
		Scan(&p.LibraryID, &p.WorkerPath, &mode, &p.ServerPath, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, false, nil
	}
	if err != nil {
		return Probe{}, false, err
	}
	p.Write = mode == ModeReadWrite
	if at.Valid {
		p.StartedAt = time.Unix(at.Int64, 0).UTC()
	}
	return p, true, nil
}

// PendingTests is every probe the worker has not answered yet, for its next hello.
func (s *Store) PendingTests(ctx context.Context, workerID string) ([]Probe, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT wl.probe_id, wl.library_id, wl.worker_path, wl.mode,
			l.path, wl.tested_at
		FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id
		WHERE wl.worker_id = ? AND wl.test_state = 'pending' AND wl.probe_id <> ''`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Probe
	for rows.Next() {
		p := Probe{WorkerID: workerID}
		var mode string
		var at sql.NullInt64
		if err := rows.Scan(&p.ID, &p.LibraryID, &p.WorkerPath, &mode, &p.ServerPath, &at); err != nil {
			return nil, err
		}
		p.Write = mode == ModeReadWrite
		if at.Valid {
			p.StartedAt = time.Unix(at.Int64, 0).UTC()
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EndTest records a test's end: state ok or failed with the sentence and the time. ok is false when
// the test already ended, so a late answer changes nothing. The probe id is cleared with it.
func (s *Store) EndTest(ctx context.Context, workerID, probeID, state, message string, now time.Time) (bool, error) {
	var ended bool
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE worker_libraries SET test_state = ?, tested_at = ?,
			test_message = ?, probe_id = ''
			WHERE worker_id = ? AND probe_id = ? AND test_state = 'pending'`,
			state, now.Unix(), message, workerID, probeID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		ended = n == 1
		return nil
	})
	return ended, err
}

// ExpiringTests is the tests ExpireTests would end for the same before: pending, started at or before it, and
// still holding a probe. It only reads, so the caller can remove the probe files before the tests read as ended.
func (s *Store) ExpiringTests(ctx context.Context, workerID string, before time.Time) ([]Probe, error) {
	return expiringTests(ctx, s.db.Read(), workerID, before)
}

// expiringTests reads the tests ExpiringTests names, from a database or a transaction.
func expiringTests(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, workerID string, before time.Time) ([]Probe, error) {
	rows, err := q.QueryContext(ctx, `SELECT wl.probe_id, wl.library_id, l.path
		FROM worker_libraries wl JOIN libraries l ON l.id = wl.library_id
		WHERE wl.worker_id = ? AND wl.test_state = 'pending' AND wl.tested_at <= ? AND wl.probe_id <> ''`,
		workerID, before.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Probe
	for rows.Next() {
		p := Probe{WorkerID: workerID}
		if err := rows.Scan(&p.ID, &p.LibraryID, &p.ServerPath); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ExpireTests ends every test that started at or before before as failed, with message. It answers the
// tests it ended, with the folder they compared, so the caller can tell the page. A caller that removes probe
// files lists them with ExpiringTests first, so a folder that reads as ended is already clean. A worker's
// heartbeat and the worker page both call it, so nothing waits forever, and a server that restarted ends them
// the same way.
func (s *Store) ExpireTests(ctx context.Context, workerID string, before, now time.Time, message string) ([]Probe, error) {
	var ended []Probe
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		ended, err = expiringTests(ctx, tx, workerID, before)
		if err != nil {
			return err
		}
		for _, p := range ended {
			if _, err := tx.ExecContext(ctx, `UPDATE worker_libraries SET test_state = 'failed', tested_at = ?,
				test_message = ?, probe_id = '' WHERE worker_id = ? AND probe_id = ?`,
				now.Unix(), message, workerID, p.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ended, nil
}

// untestedMessage is the sentence a saved mapping carries until a test: the no-folder sentence when there is no folder.
func untestedMessage(workerPath string) string {
	if strings.TrimSpace(workerPath) == "" {
		return NoFolderMessage
	}
	return ""
}
