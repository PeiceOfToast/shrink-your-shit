// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStageNamesTheFolderForItsJob: a job's staging folder carries its id, in the segment before the random part,
// so a later attempt can find it and another job's folder cannot be mistaken for it. A file whose name looks like
// a tag does not move the tag.
func TestStageNamesTheFolderForItsJob(t *testing.T) {
	base := t.TempDir()
	st, err := StageIn(base, filepath.Join(base, "a b.c.mkv"), 42)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(st.Folder)
	name := filepath.Base(st.Folder)
	if !strings.HasPrefix(name, ".a b.c.job42.") || !strings.HasSuffix(name, ".syp-tmp") {
		t.Fatalf("folder name %q is not .<stem>.job42.<random>.syp-tmp", name)
	}
	if !jobStaging(name, 42) || jobStaging(name, 7) {
		t.Errorf("jobStaging(%q) answers for the wrong job", name)
	}

	tricky, err := StageIn(base, filepath.Join(base, "a.job42.c.mkv"), 7)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tricky.Folder)
	if got := filepath.Base(tricky.Folder); !jobStaging(got, 7) || jobStaging(got, 42) {
		t.Errorf("a stem that looks like a tag was read as the tag: %q", got)
	}
}

// TestSweepJobRemovesOnlyThisJobsLeftover: a dropped share leaves an attempt's staging folder on the share. The
// job's next attempt removes it, and nothing else: another job staging the same film beside it keeps its folder,
// a link with our name goes without its target, and a folder holding a stranger's file is left and reported.
func TestSweepJobRemovesOnlyThisJobsLeftover(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "film.mkv")

	left, err := StageIn(dir, dst, 42)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left.Path, []byte("half an encode"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(left.Folder, "sub.1.srt"))

	busy, err := StageIn(dir, dst, 43)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(busy.Folder) })
	if err := os.WriteFile(busy.Path, []byte("still encoding"), 0o600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "keep.mkv")
	mustWrite(t, target)
	link := filepath.Join(dir, ".film.job42.link.syp-tmp")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	stranger := filepath.Join(dir, ".film.job42.notes.syp-tmp")
	mustMkdir(t, stranger)
	mustWrite(t, filepath.Join(stranger, "notes.txt"))

	rep, err := SweepJob(dir, dst, 42)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(left.Folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("this job's leftover is still there: %v", err)
	}
	if _, err := os.Stat(busy.Folder); err != nil {
		t.Fatalf("another job's staging folder was removed: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("the link's target must survive: %v", err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Error("the link itself should be removed as a link")
	}
	if _, err := os.Stat(stranger); err != nil {
		t.Fatalf("a folder holding a stranger's file must be left: %v", err)
	}
	if len(rep.Removed) != 2 || len(rep.Left) != 1 {
		t.Fatalf("report = %+v, want the leftover and the link removed and the stranger's folder left", rep)
	}
}

// TestSweepJobLeavesAFolderBesideAnAbsentBase: a staging folder whose folder is gone is nothing to clear, not an
// error: the run that follows reports the real problem.
func TestSweepJobLeavesAFolderBesideAnAbsentBase(t *testing.T) {
	dir := t.TempDir()
	rep, err := SweepJob("", filepath.Join(dir, "gone", "film.mkv"), 42)
	if err != nil || len(rep.Removed) != 0 || len(rep.Left) != 0 {
		t.Fatalf("report = %+v, err = %v; want nothing and no error", rep, err)
	}
}
