// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package worker

import (
	"context"
	"database/sql"
	"errors"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Builtin is the in-process Source: a thin adapter over the jobs queue. It builds each job's flow input from the
// library, the file as the scan recorded it, and the workflow's published revision.
type Builtin struct {
	Queue *jobs.Queue
	DB    *store.DB
	Flows *flow.Store
	// Space is the low-space gate: a short disk takes no job (nil means no gate).
	Space *Space
	// Leave is the speed rule (field-test finding 1): a job a faster peer would finish much sooner is left for it. nil
	// takes the next job.
	Leave jobs.LeaveFunc
}

// Claim takes the next job, or returns nil when none is ready.
func (b Builtin) Claim(ctx context.Context, workerID string) (*Work, error) {
	// The claim order is the queueOrder setting (page 11); an unset value is newest, and so is one the
	// settings page would never save (a hand-edited database), rather than every claim failing.
	opts := jobs.ClaimOptions{Leave: b.Leave}
	if b.Space != nil {
		libs, stopAll := b.Space.Gate(ctx, b.DB)
		if stopAll {
			return nil, nil
		}
		if libs != nil {
			opts.Libraries = libs
		}
	}
	if b.DB != nil {
		opts.Order = jobs.Order(settings.Get(ctx, b.DB, "processing.queueOrder", string(jobs.OrderNewest)))
		switch opts.Order {
		case jobs.OrderNewest, jobs.OrderOldest, jobs.OrderLargest, jobs.OrderSmallest:
		default:
			opts.Order = jobs.OrderNewest
		}
	}
	j, err := b.Queue.Claim(ctx, workerID, opts)
	if err != nil || j == nil {
		return nil, err
	}
	in, err := b.input(ctx, *j, workerID)
	var tr *transientError
	return &Work{Job: *j, In: in, Err: err, Transient: errors.As(err, &tr)}, nil
}

// transientError marks a database read in input that failed for now. The job retries instead of failing.
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

func (b Builtin) input(ctx context.Context, j jobs.Job, workerID string) (flow.RunInput, error) {
	var root, rel, fileID, point string
	var size, mtime int64
	var shareID sql.NullInt64
	err := b.DB.Read().QueryRowContext(ctx, `
		SELECT l.path, f.rel_path, f.size, f.mtime, f.file_id, l.share_id, COALESCE(s.point, '')
		FROM files f JOIN libraries l ON l.id = f.library_id
		LEFT JOIN shares s ON s.id = l.share_id
		WHERE f.id = ?`, j.FileID).Scan(&root, &rel, &size, &mtime, &fileID, &shareID, &point)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return flow.RunInput{}, errors.New("the file is no longer in its library")
		}
		return flow.RunInput{}, &transientError{err}
	}
	wf, err := b.Flows.Get(ctx, j.WorkflowID)
	if errors.Is(err, flow.ErrNotFound) {
		return flow.RunInput{}, errors.New("the workflow is no longer there")
	}
	if err != nil {
		return flow.RunInput{}, &transientError{err}
	}
	// The revision the job was queued with, so a publish after it was queued does not change what
	// it runs. A job queued before the revision was recorded falls back to the current one.
	rev := j.WorkflowRev
	if rev == 0 {
		rev = wf.CurrentRev
	}
	if rev == 0 {
		return flow.RunInput{}, errors.New("the workflow has no published revision")
	}
	return flow.RunInput{
		JobID: j.ID, Attempt: j.Attempt, LibraryID: strconv.FormatInt(j.LibraryID, 10), WorkerID: workerID,
		WorkflowID: j.WorkflowID, Revision: rev,
		LibraryRoot: root, Source: filepath.Join(root, rel),
		OnShare: shareID.Valid, SharePoint: point,
		Size: size, MTime: time.Unix(0, mtime).UTC(), FileID: fileID,
	}, nil
}

// Finish writes a job's result.
func (b Builtin) Finish(ctx context.Context, id int64, attempt int, r jobs.Result) error {
	return b.Queue.Finish(ctx, id, attempt, r)
}

// Requeue puts a running job back to waiting. It is not a try.
func (b Builtin) Requeue(ctx context.Context, id int64, why string) error {
	return b.Queue.Requeue(ctx, id, why)
}

// Cancel cancels a job.
func (b Builtin) Cancel(ctx context.Context, id int64) error {
	_, err := b.Queue.Cancel(ctx, id)
	return err
}

// Running says whether the job is still running in the queue.
func (b Builtin) Running(ctx context.Context, id int64) (bool, error) {
	j, err := b.Queue.Get(ctx, id)
	if err != nil {
		return false, err
	}
	return j.State == jobs.Running, nil
}
