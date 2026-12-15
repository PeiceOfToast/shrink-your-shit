// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
)

// Staged is a private output file that has not been placed yet. Folder holds only the file; Path is where the
// encoder writes; id is the file's identity (fsx.FileID), checked again before the move (L-SAFE-12).
type Staged struct {
	Folder string
	Path   string
	id     string
}

// Adopt is a staged file this process did not make: a paired machine wrote it in a staging folder beside the
// destination on a shared folder, and the server commits it. Folder and path are this process's own view of the
// file; its identity is read now, and Place checks it again before the move (L-REM-3).
func Adopt(folder, path string) (Staged, error) {
	id, err := fsx.FileID(path)
	if err != nil {
		return Staged{}, fmt.Errorf("adopt %s: %w", path, err)
	}
	return Staged{Folder: folder, Path: path, id: id}, nil
}

// Stage makes a private folder next to dst and creates the output file in it, exclusively, mode 0600. Nothing
// appears at dst until Place. The folder name is unpredictable (MkdirTemp), so another program cannot guess it;
// jobID goes into it the way StageIn describes.
func Stage(dst string, jobID int64) (Staged, error) {
	return StageIn(filepath.Dir(dst), dst, jobID)
}

// StageIn is Stage with the private folder made in base instead of next to dst. A try uses it so a
// killed process leaves nothing in the original's folder.
//
// jobID is the job the folder is staged for, or 0 for a try. A job's id goes into the folder's name
// (.<stem>.job<N>.<random>.syp-tmp), so a later attempt of that job can find and remove what a dropped
// share stopped this one from clearing, and another job staging beside it cannot match (SweepJob).
func StageIn(base, dst string, jobID int64) (Staged, error) {
	dir := base
	name := filepath.Base(dst)
	ext := filepath.Ext(name)
	// MkdirTemp replaces the first "*" in the pattern, so a stray "*" in the name must not take its place.
	stem := strings.ReplaceAll(strings.TrimSuffix(name, ext), "*", "_")
	tag := ""
	if jobID != 0 {
		tag = fmt.Sprintf(".job%d", jobID)
	}
	folder, err := os.MkdirTemp(dir, "."+stem+tag+".*.syp-tmp")
	if err != nil {
		return Staged{}, fmt.Errorf("stage %s: %w", dst, err)
	}
	path := filepath.Join(folder, "out"+ext)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		os.RemoveAll(folder)
		return Staged{}, fmt.Errorf("stage %s: %w", dst, err)
	}
	if err := f.Close(); err != nil {
		os.RemoveAll(folder)
		return Staged{}, fmt.Errorf("stage %s: %w", dst, err)
	}
	id, err := fsx.FileID(path)
	if err != nil {
		os.RemoveAll(folder)
		return Staged{}, fmt.Errorf("stage %s: %w", dst, err)
	}
	return Staged{Folder: folder, Path: path, id: id}, nil
}
