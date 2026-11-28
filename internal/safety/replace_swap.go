// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
)

// SwapPlan is one replace: the original, the new file written beside the job, and the name the new file takes.
type SwapPlan struct {
	JobID    int64
	Original string // the file being replaced
	Staged   string // the new file the job wrote
	Final    string // the name the new file takes: the original's stem with the new extension
	KeepDays int    // 0 deletes the trash copy right after a verified swap (L-SAFE-6)
}

// SwapResult says where the original went and whether the trash copy was kept.
type SwapResult struct {
	Trash  string
	Final  string
	Purged bool
}

// ErrSwapFailed means the new file did not reach its name; the original was put back, so nothing is lost.
var ErrSwapFailed = errors.New("the new file could not be placed, so the original was put back")

// ErrStrangerInTrash means a file that was not the original took the name and was moved to the trash, and it could
// not be put back. It is in the trash folder; the original was not replaced (review #865).
var ErrStrangerInTrash = errors.New("safety: a file that was not the original was moved to the trash and could not be put back")

// ErrRecordNotSettled means the swap happened, but the journal row could not be marked settled. The new file is at its
// name and the original is in the trash; the row stays "moving" for recovery to settle (review #865).
var ErrRecordNotSettled = errors.New("safety: the swap happened, but its record could not be settled")

// ErrPutBackFailed means the new file did not reach its name and the original could not be put back. It is never
// reported as done: the row is "attention" and the original is still in the trash.
var ErrPutBackFailed = errors.New("safety: the new file could not be placed and the original could not be put back")

// crashHook is a test hook: it runs after each numbered step of a swap, so a test can kill the process there
// (L-SAFE-8's kill test). It is nil outside tests.
var crashHook func(step int)

// hookAfterOriginalMoved is a test hook that runs once the original is in the trash, to change the folder in the
// window between two moves.
var hookAfterOriginalMoved = func() {}

// hookBeforeOriginalMove is a test hook that runs after the source check and before the move, the window in which a
// stranger's file could take the name (review #865).
var hookBeforeOriginalMove = func() {}

// hookBeforePutBack and hookBeforeSettle are test hooks: the first runs before a stranger's put-back, the second before
// the row is settled after a verified swap (review #865 add-on).
var (
	hookBeforePutBack = func() {}
	hookBeforeSettle  = func() {}
)

// hookAfterFinalMoved is a test hook that runs once the new file is at its name and before it is checked there, the
// window in which a share's rename moves the file's observed mtime.
var hookAfterFinalMoved = func() {}

func crashPoint(step int) {
	if crashHook != nil {
		crashHook(step)
	}
}

// Swap replaces the original with the staged file. The steps follow L-SAFE-8: the trash folder, the identities, the
// trash path, the journal row, the original into the trash, the new file into the name, then the row is settled.
// The source is checked against its identity before each move (L-SAFE-5); a move never overwrites (L-SAFE-10).
func Swap(ctx context.Context, j *Journal, p SwapPlan) (SwapResult, error) {
	libDir := filepath.Dir(p.Original)
	trashDir, err := ensureTrash(libDir) // step 1
	if err != nil {
		return SwapResult{}, err
	}
	crashPoint(1)

	origID, err := identify(p.Original) // step 2
	if err != nil {
		return SwapResult{}, fmt.Errorf("identify the original: %w", err)
	}
	if origID.Links > 1 {
		return SwapResult{}, ErrSharedSource
	}
	newID, err := identify(p.Staged)
	if err != nil {
		return SwapResult{}, fmt.Errorf("identify the new file: %w", err)
	}
	afterIdentify(p.Original)
	crashPoint(2)

	trash, err := trashPath(trashDir, p.Original, p.JobID) // step 3
	if err != nil {
		return SwapResult{}, err
	}
	crashPoint(3)

	row := Row{JobID: p.JobID, Original: p.Original, Trash: trash, Staged: p.Staged, Final: p.Final, Orig: origID, New: newID}
	id, err := j.Begin(ctx, row) // step 4: the journal row is written before anything moves
	if err != nil {
		return SwapResult{}, fmt.Errorf("write the replace journal: %w", err)
	}
	crashPoint(4)

	// Step 5: the original into the trash, after the source check.
	if err := unchanged(p.Original, origID); err != nil {
		_ = j.SetState(ctx, id, StateRolledBack)
		return SwapResult{}, err
	}
	hookBeforeOriginalMove()
	if err := fsx.RenameNoReplace(p.Original, trash); err != nil {
		_ = j.SetState(ctx, id, StateRolledBack)
		return SwapResult{}, fmt.Errorf("move the original to the trash: %w", err)
	}
	// The check above ran on the path, so a file put at the name in the window before the move would be the one
	// moved. The trash copy is identified against the recorded original: a mismatch is put back (no-replace) and the
	// row waits for a person. The stranger is never lost or replaced (review #865).
	if got, err := identify(trash); err != nil || !sameIdent(got, origID) {
		hookBeforePutBack()
		if rerr := fsx.RenameNoReplace(trash, p.Original); rerr != nil {
			_ = j.SetState(ctx, id, StateAttention)
			return SwapResult{}, fmt.Errorf("%w (%v)", ErrStrangerInTrash, rerr)
		}
		_ = j.SetState(ctx, id, StateAttention)
		return SwapResult{}, ErrSourceChanged
	}
	hookAfterOriginalMoved()
	crashPoint(5)

	// Step 6: the new file into the name, after its own check. A failure puts the original back. The staged file is
	// checked by unchanged() — its identity, size and times — retried across a share's attribute cache, which can
	// answer a value a moment stale for up to a second after it was written, and a stall while the original went to
	// the trash is long enough for that. The check is never loosened to size and a sampled hash: a same-size edit
	// outside the samples would slip past it (#945).
	if err := stagedUnchanged(p.Staged, newID); err != nil {
		return SwapResult{}, restoreOriginal(ctx, j, id, row, false, ErrSourceChanged)
	}
	if err := fsx.RenameNoReplace(p.Staged, p.Final); err != nil {
		return SwapResult{}, restoreOriginal(ctx, j, id, row, false, fmt.Errorf("%w: %v", ErrSwapFailed, err))
	}
	hookAfterFinalMoved()
	// The file was renamed into place, so it is checked by its content: on a share the client and the server can
	// report the same file's mtime a few milliseconds apart after the rename.
	if !sameContent(p.Final, newID) {
		return SwapResult{}, restoreOriginal(ctx, j, id, row, true, ErrSwapFailed)
	}
	crashPoint(6)

	// Step 7: settle the row. With keep 0 the trash copy goes now that the swap is verified.
	res := SwapResult{Trash: trash, Final: p.Final}
	hookBeforeSettle()
	if p.KeepDays == 0 {
		if err := os.Remove(trash); err != nil {
			// The swap is verified; the copy stays and the row stays "done" for the sweep to report.
			_ = j.SetState(ctx, id, StateDone)
			return res, nil
		}
		res.Purged = true
		if err := j.SetState(ctx, id, StatePurged); err != nil {
			return res, fmt.Errorf("%w: %v", ErrRecordNotSettled, err)
		}
	} else if err := j.SetState(ctx, id, StateDone); err != nil {
		return res, fmt.Errorf("%w: %v", ErrRecordNotSettled, err)
	}
	crashPoint(7)
	return res, nil
}

// stagedRechecks is how many more times step 6 reads the staged file after a failed check, and stagedRecheckWait is
// the pause between reads: about five seconds in all, enough to cross a share's attribute cache (actimeo is a second).
// A test makes the pause zero.
const stagedRechecks = 3

var stagedRecheckWait = 1500 * time.Millisecond

// stagedUnchanged is step 6's check: unchanged(), retried across a share's attribute cache. A cached answer can
// differ from the identity recorded when the file was written; the fresh read once the cache expires agrees with
// it. A file that keeps answering differently — a same-size edit moves its times — is refused.
func stagedUnchanged(staged string, want Ident) error {
	err := unchanged(staged, want)
	for i := 0; i < stagedRechecks && err != nil; i++ {
		time.Sleep(stagedRecheckWait)
		err = unchanged(staged, want)
	}
	return err
}

// restoreOriginal undoes a failed placement: the new file goes back to its staged name when it was placed, and the original
// returns from the trash to its name. A put-back that fails is "attention" with the original still in the trash,
// and the error says so; it is never reported as done.
func restoreOriginal(ctx context.Context, j *Journal, id int64, row Row, newPlaced bool, cause error) error {
	if newPlaced {
		if err := fsx.RenameNoReplace(row.Final, row.Staged); err != nil {
			_ = j.SetState(ctx, id, StateAttention)
			return fmt.Errorf("%w (%v)", ErrPutBackFailed, cause)
		}
	}
	if err := fsx.RenameNoReplace(row.Trash, row.Original); err != nil {
		_ = j.SetState(ctx, id, StateAttention)
		return fmt.Errorf("%w (%v)", ErrPutBackFailed, cause)
	}
	_ = j.SetState(ctx, id, StateRolledBack)
	return cause
}

// sameIdent is the recorded identity of a file: the same file, size, mtime and sample hash.
func sameIdent(got, want Ident) bool {
	return got.FileID == want.FileID && got.Size == want.Size && got.MTime == want.MTime && got.Hash == want.Hash
}
