// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package jobs

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// Speed-aware claims (field-test finding 1): a worker leaves a job for a peer that would finish it much sooner.

const (
	// SpeedSamples is how many finished runs a worker's speed is the median of.
	SpeedSamples = 5
	// LookAhead is how many candidates one claim may leave for others before it takes nothing this poll.
	LookAhead = 5
)

// Candidate is a job a claim is about to take, as a leave rule reads it: its library and its length in milliseconds
// (0 when the file's probe is not known, which never holds a job back).
type Candidate struct {
	ID        int64
	LibraryID int64
	LengthMS  int64
}

// Peer is another worker as the leave rule reads it: its name for the reason a job shows, its measured speed (x
// realtime, 0 when it has none) and how long until it has a free place (0 when it has one now).
type Peer struct {
	Name  string
	Speed float64
	Until time.Duration
}

// Leaver is one claim's leave rule: the sentence a job shows when the worker leaves it, or "" to take it.
type Leaver func(c Candidate) string

// LeaveFunc makes a claim's Leaver. A claim calls it once, so the peers are read once per claim, not per candidate.
type LeaveFunc func(ctx context.Context) Leaver

// Leave says whether a worker of speed self (x realtime) should leave the candidate for these peers: some peer's finish
// (its wait plus the job at its speed) is under half of this worker's own time for the job. It answers the peer that
// would finish first and how much sooner than this worker would; ok is false when the job is kept. An unknown length,
// an unknown speed for this worker, or a peer with no speed never holds a job back.
func Leave(c Candidate, self float64, peers []Peer) (best Peer, saved time.Duration, ok bool) {
	// The guards come before any division: a worker with no speed would divide by zero.
	if c.LengthMS <= 0 || self <= 0 {
		return Peer{}, 0, false
	}
	length := float64(c.LengthMS)
	mine := length / self // ms, this worker's time for the job
	var gain float64
	for _, p := range peers {
		if p.Speed <= 0 {
			continue
		}
		finish := float64(p.Until)/float64(time.Millisecond) + length/p.Speed // ms
		if finish < mine/2 {
			if g := mine - finish; !ok || g > gain {
				best, gain, ok = p, g, true
			}
		}
	}
	return best, time.Duration(gain * float64(time.Millisecond)), ok
}

// Speed is a worker's measured speed: the median of its last SpeedSamples finished runs, each the media's length over
// the run's wall time (x realtime). ok is false before any run it can measure. Only finished runs count; a run that
// failed or was cancelled says nothing about how fast the worker is.
func (q *Queue) Speed(ctx context.Context, workerID string) (float64, bool, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT a.started_at, a.finished_at, COALESCE(f.probe, '')
		FROM job_attempts a
		JOIN jobs j ON j.id = a.job_id
		LEFT JOIN files f ON f.id = j.file_id
		WHERE a.worker_id = ? AND a.finished_at IS NOT NULL
			AND a.outcome IN ('smaller', 'bigger_kept', 'bigger_replaced')
		ORDER BY a.finished_at DESC, a.id DESC LIMIT ?`, workerID, SpeedSamples)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	var ratios []float64
	for rows.Next() {
		var started, finished int64
		var probe string
		if err := rows.Scan(&started, &finished, &probe); err != nil {
			return 0, false, err
		}
		length := probeLengthMS(probe)
		wall := finished - started
		if length > 0 && wall > 0 {
			ratios = append(ratios, float64(length)/float64(wall))
		}
	}
	if err := rows.Err(); err != nil || len(ratios) == 0 {
		return 0, false, err
	}
	sort.Float64s(ratios)
	mid := len(ratios) / 2
	if len(ratios)%2 == 1 {
		return ratios[mid], true, nil
	}
	return (ratios[mid-1] + ratios[mid]) / 2, true, nil
}

// setLeft, clearLeft and LeftReason keep the sentence a waiting job shows when a worker left it for a faster peer.
func (q *Queue) setLeft(id int64, why string) {
	q.leftMu.Lock()
	defer q.leftMu.Unlock()
	if q.left == nil {
		q.left = map[int64]string{}
	}
	q.left[id] = why
}

func (q *Queue) clearLeft(id int64) {
	q.leftMu.Lock()
	defer q.leftMu.Unlock()
	delete(q.left, id)
}

// LeftReason is the sentence a waiting job shows because a worker left it for a faster peer; "" when none is kept.
func (q *Queue) LeftReason(id int64) string {
	q.leftMu.Lock()
	defer q.leftMu.Unlock()
	return q.left[id]
}

// candidate is a job's library and length, for a leave rule.
func (q *Queue) candidate(ctx context.Context, jobID int64) (Candidate, error) {
	c := Candidate{ID: jobID}
	if err := q.db.Read().QueryRowContext(ctx, `SELECT library_id FROM jobs WHERE id = ?`, jobID).Scan(&c.LibraryID); err != nil {
		return Candidate{}, err
	}
	length, err := q.LengthMS(ctx, jobID)
	if err != nil {
		return Candidate{}, err
	}
	c.LengthMS = length
	return c, nil
}

// LengthMS is the candidate's media length from its file's probe; 0 when the library has not recorded one.
func (q *Queue) LengthMS(ctx context.Context, jobID int64) (int64, error) {
	var probe string
	err := q.db.Read().QueryRowContext(ctx, `SELECT COALESCE(f.probe, '')
		FROM jobs j LEFT JOIN files f ON f.id = j.file_id WHERE j.id = ?`, jobID).Scan(&probe)
	if err != nil {
		return 0, err
	}
	return probeLengthMS(probe), nil
}

// RunningRemaining is how long each of the worker's running jobs has left, at speed x realtime: its length over the
// speed, less the time it has run. A job of unknown length, or a worker with no speed, reports nothing for it.
func (q *Queue) RunningRemaining(ctx context.Context, workerID string, speed float64, now time.Time) ([]time.Duration, error) {
	rows, err := q.db.Read().QueryContext(ctx, `SELECT a.started_at, COALESCE(f.probe, '')
		FROM job_attempts a
		JOIN jobs j ON j.id = a.job_id
		LEFT JOIN files f ON f.id = j.file_id
		WHERE a.worker_id = ? AND a.finished_at IS NULL AND j.state = 'running'`, workerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Duration
	for rows.Next() {
		var started int64
		var probe string
		if err := rows.Scan(&started, &probe); err != nil {
			return nil, err
		}
		length := probeLengthMS(probe)
		if length <= 0 || speed <= 0 {
			continue
		}
		total := time.Duration(float64(length)/speed) * time.Millisecond
		left := total - now.Sub(time.UnixMilli(started))
		if left < 0 {
			left = 0
		}
		out = append(out, left)
	}
	return out, rows.Err()
}

// probeLengthMS reads durationMs from a file's stored probe; 0 when there is none.
func probeLengthMS(probe string) int64 {
	if probe == "" {
		return 0
	}
	var p struct {
		DurationMS int64 `json:"durationMs"`
	}
	if json.Unmarshal([]byte(probe), &p) != nil {
		return 0
	}
	return p.DurationMS
}
