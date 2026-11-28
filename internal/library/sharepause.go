// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// ShareProbeTimeout bounds one look at a share's mount. A stat on a dead mount can hang for minutes,
// so every share predicate runs in a goroutine that the caller stops waiting for (risk 2, the #912
// lesson). The abandoned goroutine holds no lock and touches nothing but the file system.
const ShareProbeTimeout = 5 * time.Second

// statMountPoint is the stat the predicate makes; its own variable so a test can make it block.
var statMountPoint = os.Lstat

// ShareDown reports whether point is no longer a live mount: the predicate the scan, the engine and
// the resume all use (S3-7 §3). It is down when the point does not answer as a folder (a missing
// point, or a stat that failed with ENOTCONN, ESTALE or EIO), when the point is a link — never
// followed, so the check cannot be aimed at another folder (#934) — or when the mount table has no
// line for it. A computer with no mount table at all falls back to the stat alone.
//
// An empty point is down: a share nothing was ever mounted from cannot answer, and treating it as a
// folder on this computer would mark a library's files gone.
func ShareDown(point string) bool {
	if point == "" {
		return true
	}
	point = filepath.Clean(point)
	fi, err := statMountPoint(point)
	if err != nil {
		if isDropError(err) {
			return true
		}
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		// Any other refusal (permission, say) is not the share dropping: the mount table decides.
	} else if fi.Mode()&os.ModeSymlink != 0 {
		return true
	}
	mounts := readMounts()
	if mounts == nil {
		return false
	}
	for _, m := range mounts {
		if m.Point == point {
			return false
		}
	}
	return true
}

// ShareDownWithin is ShareDown in a bounded goroutine: it answers within the timeout, and a point
// that has not answered by then is taken as down, which is what a mount that hangs is. within <= 0
// means ShareProbeTimeout.
func ShareDownWithin(ctx context.Context, point string, within time.Duration) bool {
	if within <= 0 {
		within = ShareProbeTimeout
	}
	done := make(chan bool, 1)
	go func() { done <- ShareDown(point) }()
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case down := <-done:
		return down
	case <-ctx.Done():
		return true
	case <-t.C:
		return true
	}
}

// MarkShareDown pauses a library because its share is not connected: it sets share_paused and, the
// first time only, share_down_at (the moment of the drop, which is what the page shows; a later
// scan noticing the same drop keeps it), and puts share.down on the log the first time. The person's
// own pause is not touched. It answers the drop's time.
func (c *Catalog) MarkShareDown(ctx context.Context, id int64) (time.Time, error) {
	now := c.clock().UTC().Truncate(time.Millisecond)
	var (
		first   bool
		downAt  time.Time
		name    string
		address string
	)
	err := c.db.Tx(ctx, func(tx *sql.Tx) error {
		var paused int
		var at sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT l.share_paused, l.share_down_at, l.name, COALESCE(s.address, '')
			FROM libraries l LEFT JOIN shares s ON s.id = l.share_id
			WHERE l.id = ?`, id).Scan(&paused, &at, &name, &address)
		if err != nil {
			return err
		}
		if paused != 0 && at.Valid {
			downAt = time.UnixMilli(at.Int64).UTC()
			return nil // already down: its drop time and its log line stand
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE libraries SET share_paused = 1, share_down_at = ? WHERE id = ?`, now.UnixMilli(), id); err != nil {
			return err
		}
		first = true
		downAt = now
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	if first {
		c.event(events.Event{
			Level: events.LevelWarn, Kind: events.KindShareDown, Source: "library",
			Code: "share.down", LibraryID: strconv.FormatInt(id, 10),
			Message: "The share " + address + " is not connected, so \"" + name + "\" waits for it.",
			Data:    map[string]any{"share": address, "since": downAt.Format(time.RFC3339)},
		})
	}
	return downAt, nil
}

// MarkShareUp clears a library's share pause and nothing else: a library the person paused stays
// paused (L-SCAN-7). It puts share.up on the log when it cleared something.
func (c *Catalog) MarkShareUp(ctx context.Context, id int64) (bool, error) {
	var (
		cleared bool
		name    string
		address string
	)
	err := c.db.Tx(ctx, func(tx *sql.Tx) error {
		var paused int
		err := tx.QueryRowContext(ctx, `
			SELECT l.share_paused, l.name, COALESCE(s.address, '')
			FROM libraries l LEFT JOIN shares s ON s.id = l.share_id
			WHERE l.id = ?`, id).Scan(&paused, &name, &address)
		if err != nil {
			return err
		}
		if paused == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE libraries SET share_paused = 0, share_down_at = NULL WHERE id = ?`, id); err != nil {
			return err
		}
		cleared = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if cleared {
		c.event(events.Event{
			Level: events.LevelInfo, Kind: events.KindShareUp, Source: "library",
			Code: "share.up", LibraryID: strconv.FormatInt(id, 10),
			Message: "The share " + address + " answers again, so \"" + name + "\" is not paused for it any more.",
			Data:    map[string]any{"share": address},
		})
	}
	return cleared, nil
}

// ResumeShare clears the share pause of every library on one share and answers them. Only that
// share's libraries are touched: a pause another share (or the person) set stays. The caller starts
// a scan for the ones the person has not paused.
func (c *Catalog) ResumeShare(ctx context.Context, shareID int64) ([]Library, error) {
	libs, err := c.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	var resumed []Library
	for _, lib := range libs {
		if lib.ShareID == nil || *lib.ShareID != shareID || !lib.SharePaused {
			continue
		}
		cleared, err := c.MarkShareUp(ctx, lib.ID)
		if err != nil {
			return resumed, err
		}
		if cleared {
			lib.SharePaused, lib.ShareDownAt = false, nil
			resumed = append(resumed, lib)
		}
	}
	return resumed, nil
}

// SharePausedLibraries is every library waiting for its share, for the resume loop.
func (c *Catalog) SharePausedLibraries(ctx context.Context) ([]Library, error) {
	libs, err := c.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	out := libs[:0]
	for _, lib := range libs {
		if lib.SharePaused {
			out = append(out, lib)
		}
	}
	return out, nil
}

// event puts one app event on the log; a catalog with no bus sends none.
func (c *Catalog) event(e events.Event) {
	if c.Bus == nil {
		return
	}
	_ = c.Bus.Emit(e)
}
