// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// KeepOriginalsKey is the settings key for processing.keepOriginalsDays (page 11).
const KeepOriginalsKey = "processing.keepOriginalsDays"

// DefaultKeepDays is how long a replaced original stays in the trash when the setting is not set (L-SAFE-6).
const DefaultKeepDays = 7

// MaxKeepDays is the most a setting may keep an original.
const MaxKeepDays = 365

// ErrNotFound means the trash has no such entry.
var ErrNotFound = errors.New("safety: no such trash entry")

// Refusals of a restore. Each leaves the library as it was: the original stays in the trash and the converted file is
// not touched.
var (
	// ErrOriginalGone means the original is no longer in the trash as recorded (purged, or changed).
	ErrOriginalGone = errors.New("safety: the original is no longer in the trash")
	// ErrConvertedChanged means the converted file at its name is not the file the replace recorded.
	ErrConvertedChanged = errors.New("safety: the converted file changed or is gone, so the original was not restored")
	// ErrNameTaken means something is already at the original's name.
	ErrNameTaken = errors.New("safety: something is already at the original's name")
)

// KeepDays reads processing.keepOriginalsDays from the settings store, DefaultKeepDays when it was never set.
func (j *Journal) KeepDays(ctx context.Context) (int, error) {
	return settings.Get(ctx, j.db, KeepOriginalsKey, DefaultKeepDays), nil
}

// SetKeepDays stores processing.keepOriginalsDays through the settings store. Values outside 0..365 are refused.
func (j *Journal) SetKeepDays(ctx context.Context, days int) error {
	body := map[string]json.RawMessage{
		"processing": json.RawMessage(fmt.Sprintf(`{"keepOriginalsDays":%d}`, days)),
	}
	_, _, err := settings.Patch(ctx, j.db, settings.Options{}, body)
	return err
}

// DB is the store the journal writes to, for callers that read beside it.
func (j *Journal) DB() *store.DB { return j.db }

// TrashEntry is one replaced original still in the trash: the row it came from and when it went there.
type TrashEntry struct {
	ID       int64
	JobID    int64
	Original string
	Trash    string
	Final    string
	When     time.Time
	// OrigBytes is the original's size; NewBytes the converted file's. The saving is the difference (S3-8a).
	OrigBytes int64
	NewBytes  int64
}

// trashEntryFrom turns a done row into a trash entry.
func trashEntryFrom(r Row, when int64) TrashEntry {
	return TrashEntry{ID: r.ID, JobID: r.JobID, Original: r.Original, Trash: r.Trash, Final: r.Final, When: time.Unix(when, 0),
		OrigBytes: r.Orig.Size, NewBytes: r.New.Size}
}

// doneRows lists the rows whose swap settled with the original still in the trash, newest first.
func (j *Journal) doneRows(ctx context.Context) ([]Row, []int64, error) {
	rows, err := j.db.Read().QueryContext(ctx, `SELECT id, job_id, original, trash, staged, final, state,
		orig_file_id, orig_size, orig_mtime, orig_ctime, orig_hash,
		new_file_id, new_size, new_mtime, new_hash, updated_at
		FROM replace_journal WHERE state = 'done' ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, nil, fmt.Errorf("read the trash: %w", err)
	}
	defer rows.Close()
	var out []Row
	var when []int64
	for rows.Next() {
		var r Row
		var at int64
		if err := rows.Scan(&r.ID, &r.JobID, &r.Original, &r.Trash, &r.Staged, &r.Final, &r.State,
			&r.Orig.FileID, &r.Orig.Size, &r.Orig.MTime, &r.Orig.CTime, &r.Orig.Hash,
			&r.New.FileID, &r.New.Size, &r.New.MTime, &r.New.Hash, &at); err != nil {
			return nil, nil, err
		}
		out = append(out, r)
		when = append(when, at)
	}
	return out, when, rows.Err()
}

// Trash lists the originals still in the trash, newest first. An entry whose trash copy is not the recorded file is
// left out: it cannot be restored, and the sweep does not remove it.
func (j *Journal) Trash(ctx context.Context) ([]TrashEntry, error) {
	rows, when, err := j.doneRows(ctx)
	if err != nil {
		return nil, err
	}
	var out []TrashEntry
	for i, r := range rows {
		if matches(r.Trash, r.Orig) {
			out = append(out, trashEntryFrom(r, when[i]))
		}
	}
	return out, nil
}

// Entry reads one trash row by its journal id, whatever its state.
func (j *Journal) Entry(ctx context.Context, id int64) (Row, int64, error) {
	var r Row
	var at int64
	err := j.db.Read().QueryRowContext(ctx, `SELECT id, job_id, original, trash, staged, final, state,
		orig_file_id, orig_size, orig_mtime, orig_ctime, orig_hash,
		new_file_id, new_size, new_mtime, new_hash, updated_at
		FROM replace_journal WHERE id = ?`, id).Scan(&r.ID, &r.JobID, &r.Original, &r.Trash, &r.Staged, &r.Final, &r.State,
		&r.Orig.FileID, &r.Orig.Size, &r.Orig.MTime, &r.Orig.CTime, &r.Orig.Hash,
		&r.New.FileID, &r.New.Size, &r.New.MTime, &r.New.Hash, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, 0, ErrNotFound
	}
	return r, at, err
}

// AttentionEntry is a row a person must look at, with when it was last written.
type AttentionEntry struct {
	Row  Row
	When time.Time
}

// Attention lists the rows a person must look at: a swap that could not be settled or put back.
func (j *Journal) Attention(ctx context.Context) ([]AttentionEntry, error) {
	rows, err := j.db.Read().QueryContext(ctx, `SELECT id, job_id, original, trash, staged, final, state,
		orig_file_id, orig_size, orig_mtime, orig_ctime, orig_hash,
		new_file_id, new_size, new_mtime, new_hash, updated_at
		FROM replace_journal WHERE state = 'attention' ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("read the attention rows: %w", err)
	}
	defer rows.Close()
	var out []AttentionEntry
	for rows.Next() {
		var r Row
		var at int64
		if err := rows.Scan(&r.ID, &r.JobID, &r.Original, &r.Trash, &r.Staged, &r.Final, &r.State,
			&r.Orig.FileID, &r.Orig.Size, &r.Orig.MTime, &r.Orig.CTime, &r.Orig.Hash,
			&r.New.FileID, &r.New.Size, &r.New.MTime, &r.New.Hash, &at); err != nil {
			return nil, err
		}
		out = append(out, AttentionEntry{Row: r, When: time.Unix(at, 0)})
	}
	return out, rows.Err()
}

// hookBeforeSweepClaim is a test hook: it runs after the sweep has listed a row and before it claims the row, the window
// in which a restore can take it.
var hookBeforeSweepClaim = func(id int64) {}

// TrashSweepReport says what the daily trash sweep did.
type TrashSweepReport struct {
	Purged int // trash copies past their keep days, removed
	Kept   int // past their keep days, but the trash copy is not the recorded file, so it stays
}

// SweepTrash removes the trash copies older than keepDays. Only a copy that is still exactly the recorded original is
// removed; a row goes to "purged". A row is never moved to "attention" by the sweep (L-SAFE-6).
func SweepTrash(ctx context.Context, j *Journal, now time.Time, keepDays int) (TrashSweepReport, error) {
	var rep TrashSweepReport
	rows, when, err := j.doneRows(ctx)
	if err != nil {
		return rep, err
	}
	cutoff := now.Add(-time.Duration(keepDays) * 24 * time.Hour).Unix()
	for i, r := range rows {
		if when[i] > cutoff {
			continue
		}
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		// The row is claimed before its file is touched: a restore that has it leaves it alone (review N2).
		hookBeforeSweepClaim(r.ID)
		claimed, err := j.claim(ctx, r.ID, StateDone, StatePurged)
		if err != nil {
			return rep, err
		}
		if !claimed {
			continue
		}
		if !matches(r.Trash, r.Orig) || os.Remove(r.Trash) != nil {
			// Not the recorded original, or it would not go: the row is kept as it was.
			_, _ = j.claim(ctx, r.ID, StatePurged, StateDone)
			rep.Kept++
			continue
		}
		rep.Purged++
	}
	return rep, nil
}

// claim moves a journal row from one state to another only if it is still in the first state. It is the compare-and-set
// that stops a restore and a sweep from acting on the same trash copy (review N2). It reports whether the row moved.
func (j *Journal) claim(ctx context.Context, id int64, from, to string) (bool, error) {
	var moved bool
	err := j.db.Tx(ctx, func(tx *sql.Tx) error {
		now := j.now().Unix()
		args := append([]any{to, now}, stateTimesArgs(to, now)...)
		res, err := tx.ExecContext(ctx, `UPDATE replace_journal SET state = ?, updated_at = ?, `+stateTimesSQL+`
			WHERE id = ? AND state = ?`, append(args, id, from)...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		moved = n == 1
		return err
	})
	return moved, err
}

// holdingPath is where a restore moves the converted file while the original returns. It is named by the row, so
// recovery looks only at its own copy (review N3).
func holdingPath(trashDir string, id int64, final string) string {
	return filepath.Join(trashDir, holdingDir, strconv.FormatInt(id, 10), filepath.Base(final))
}

// removeHoldingFolder removes a row's holding folder, and the holding parent when no other row has one left. A folder
// that is not empty stays, which is the point.
func removeHoldingFolder(holding string) {
	_ = os.Remove(filepath.Dir(holding))
	_ = os.Remove(filepath.Dir(filepath.Dir(holding)))
}

// holdingDir is the folder under the trash that holds a restore's converted file.
const holdingDir = ".holding"

// hookBeforeRestoreClaim is a test hook: it runs after a restore has read its row and before it claims it, the window in
// which a sweep can purge the copy (review G1).
var hookBeforeRestoreClaim = func(id int64) {}

// hookRestoreStep is a test hook: it runs after each step of a restore, so a test can stop there.
var hookRestoreStep = func(step int) {}

// hookBeforeHoldingRemoval is a test hook: it runs after a restore recovery has verified the converted copy and before
// that copy is checked again and removed, the window in which a share's rename shows its time.
var hookBeforeHoldingRemoval = func() {}

// Restore puts a replaced original back at its name and removes the converted file, journalled so a crash part way
// is settled by Recover (L-SAFE-19). It never overwrites a name: a taken name is refused. Each refusal returns its
// sentinel and changes nothing.
//
// The row goes to "moving" before anything moves. Recover then reads the files: with the converted file still in
// place the swap is "done" again; with it gone and the original in the trash, the original is put back and the row is
// "rolled_back", which History reads as "Original restored".
func Restore(ctx context.Context, j *Journal, id int64) error {
	r, _, err := j.Entry(ctx, id)
	if err != nil {
		return err
	}
	if r.State != StateDone || !matches(r.Trash, r.Orig) {
		return ErrOriginalGone
	}
	hookBeforeRestoreClaim(id)
	// The converted file, and the copy moved aside below, are judged by their content: a share's rename can move a
	// file's observed mtime by a few milliseconds without the file changing. The original keeps the full identity.
	if !sameContent(r.Final, r.New) {
		return ErrConvertedChanged
	}
	// The converted file may sit at the original's own name (same extension); it is removed below, so only a
	// different name is checked here.
	if r.Original != r.Final && exists(r.Original) {
		return ErrNameTaken
	}
	// The row is claimed before anything moves: a sweep that got there first has purged the copy, and a row that is
	// no longer done is refused (review N2).
	claimed, err := j.claimRestore(ctx, id)
	if err != nil {
		return err
	}
	if !claimed {
		return ErrOriginalGone
	}
	hookRestoreStep(1)
	// Step 2: the converted file is moved aside into the trash, not deleted, so a refusal from here on can put it back.
	// It is identified before the move; a file that changed since the check is left where it is.
	trashDir := filepath.Dir(r.Trash)
	holding := holdingPath(trashDir, id, r.Final)
	if !sameContent(r.Final, r.New) {
		_ = j.SetState(ctx, id, StateDone)
		return ErrConvertedChanged
	}
	if err := os.MkdirAll(filepath.Dir(holding), 0o755); err != nil {
		_ = j.SetState(ctx, id, StateDone)
		return fmt.Errorf("make the restore folder: %w", err)
	}
	if err := fsx.RenameNoReplace(r.Final, holding); err != nil {
		removeHoldingFolder(holding)
		_ = j.SetState(ctx, id, StateDone)
		return fmt.Errorf("move the converted file aside: %w", err)
	}
	hookRestoreStep(2)
	// Step 3: the original returns to its name, a no-replace move. A name taken meanwhile puts the converted file back
	// where it was, so a refused restore changes nothing; if even that fails, the converted file stays in the trash
	// and the row waits for a person. Nothing is deleted on a refusal.
	if err := fsx.RenameNoReplace(r.Trash, r.Original); err != nil {
		taken := exists(r.Original)
		if backErr := fsx.RenameNoReplace(holding, r.Final); backErr != nil {
			_ = j.SetState(ctx, id, StateAttention)
			return fmt.Errorf("the original could not be put back and the converted file is in the trash folder (%s): %w", holding, err)
		}
		// The converted file is back at its name, so the folder it was held in is empty and goes (review item 3).
		removeHoldingFolder(holding)
		_ = j.SetState(ctx, id, StateDone)
		if taken {
			return ErrNameTaken
		}
		return fmt.Errorf("put the original back: %w", err)
	}
	hookRestoreStep(3)
	if !matches(r.Original, r.Orig) {
		_ = j.SetState(ctx, id, StateAttention)
		return ErrOriginalGone
	}
	// Step 4: the original is back and verified, so the converted copy is removed, and its folder with it. If that
	// removal fails the original is still restored; the copy stays in the trash and nothing is lost (review N1).
	if sameContent(holding, r.New) {
		_ = os.Remove(holding)
	}
	removeHoldingFolder(holding)
	// A crash here leaves the restore's own kind on the row, and recovery reads the finished restore from it (M2).
	hookRestoreStep(4)
	if err := j.SetState(ctx, id, StateRolledBack); err != nil {
		return fmt.Errorf("restored, but the record could not be saved: %w", err)
	}
	return nil
}

// RestoredSentence is the History line for a restored original.
const RestoredSentence = "Original restored"

// settleRestore settles a restore a crash left partway (L-SAFE-19). Restore moves the converted file aside before the
// original returns to its name, so a crash in between leaves the name empty and the converted copy in the row's own
// holding folder. The copy is found by its path and its identity, never by a scan of the trash (review N3). The
// restore is finished when the original is back, and undone when it is not: the converted file returns to its name
// and the row is done, as if the restore never began. The second result is false when there is no such copy, and the
// caller settles the row as before.
func settleRestore(r Row) (string, bool) {
	holding, ok := holdingOf(r)
	if !ok {
		return "", false
	}
	// A file at the holding path that is not the converted file is never moved or removed (review G2). The holding
	// copy got there by a rename, so it is judged by its content, like the converted file at its name.
	if !sameContent(holding, r.New) {
		return StateAttention, true
	}
	switch {
	case matches(r.Original, r.Orig):
		// The original is back at its name, so the restore reached its last step: the converted copy goes. The copy's
		// identity is checked again just before the removal (review G2): a file that is not ours stays.
		hookBeforeHoldingRemoval()
		if !sameContent(holding, r.New) {
			return StateAttention, true
		}
		if err := os.Remove(holding); err != nil {
			return StateAttention, true
		}
		removeHoldingFolder(holding)
		return StateRolledBack, true
	case matches(r.Trash, r.Orig) && !exists(r.Final):
		// The original is still in the trash: the restore is undone, and the converted file returns to its name.
		if err := fsx.RenameNoReplace(holding, r.Final); err != nil {
			return StateAttention, true
		}
		removeHoldingFolder(holding)
		return StateDone, true
	default:
		return StateAttention, true
	}
}

// holdingOf is the row's own holding path when a file is there. A file there that is not the converted file is not
// ours to touch: the row goes to attention, and holdingOf reports the path so the caller can refuse with the file
// still in place (review G2). ok is false when there is nothing to settle at that path.
func holdingOf(r Row) (string, bool) {
	if sameContent(r.Final, r.New) {
		return "", false
	}
	holding := holdingPath(filepath.Dir(r.Trash), r.ID, r.Final)
	if !exists(holding) {
		return "", false
	}
	return holding, true
}

// Migration 14 is the journal's kind (13 is the workers, #896): a swap is "replace", a restore is "restore" (review M2).
func init() {
	store.Register(store.Migration{Version: 14, Name: "journal-kind", Up: addJournalKind})
}

func addJournalKind(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE replace_journal ADD COLUMN kind TEXT NOT NULL DEFAULT 'replace'`)
	return err
}

// claimRestore is claim for a restore: the row goes done to moving and is marked a restore, in one write.
func (j *Journal) claimRestore(ctx context.Context, id int64) (bool, error) {
	var moved bool
	err := j.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE replace_journal SET state = 'moving', kind = 'restore', updated_at = ?
			WHERE id = ? AND state = 'done'`, j.now().Unix(), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		moved = n == 1
		return err
	})
	return moved, err
}
