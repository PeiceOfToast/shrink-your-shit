// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A marker in the folder the person named passes: a read mapping leaves nothing, and read_write
// leaves its own file beside the marker.
func TestCheckPathTestPassesTheSameFolder(t *testing.T) {
	dir := t.TempDir()
	read := pathTestWire{ID: "read", Path: dir, ServerPath: "/media/tv"}
	if err := os.WriteFile(filepath.Join(dir, ProbeName(read.ID)), []byte(ProbeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, message := checkPathTest(read); !ok || message != "" {
		t.Fatalf("a read mapping = %v %q; want a pass", ok, message)
	}
	if _, err := os.Stat(filepath.Join(dir, ProbeWriteName(read.ID))); !os.IsNotExist(err) {
		t.Errorf("a read mapping left a file of its own: %v", err)
	}

	write := pathTestWire{ID: "write", Path: dir, ServerPath: "/media/tv", Write: true}
	if err := os.WriteFile(filepath.Join(dir, ProbeName(write.ID)), []byte(ProbeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, message := checkPathTest(write); !ok || message != "" {
		t.Fatalf("a read_write mapping = %v %q; want a pass", ok, message)
	}
	if _, err := os.Stat(filepath.Join(dir, ProbeWriteName(write.ID))); err != nil {
		t.Errorf("a read_write mapping left no file of its own: %v", err)
	}
}

// A folder the worker can't open, and a folder where the server's marker never appeared, each get
// their own sentence.
func TestCheckPathTestSaysWhatIsWrong(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if ok, message := checkPathTest(pathTestWire{ID: "id", Path: gone}); ok ||
		message != "This worker can't open "+gone+"." {
		t.Errorf("a missing folder = %v %q", ok, message)
	}

	// The folder is there but the marker isn't: the mapping points at another folder.
	other := t.TempDir()
	if ok, message := checkPathTest(pathTestWire{ID: "id", Path: other, ServerPath: "/media/tv"}); ok ||
		message != "The worker's test file didn't appear in /media/tv. The mapping doesn't point to the same folder." {
		t.Errorf("a marker that didn't appear = %v %q", ok, message)
	}
}

// A read_write folder it may not write in says so, rather than blaming the mapping.
func TestCheckPathTestSaysWhenItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("only a non-root user is refused by a folder without write permission")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ProbeName("id")), []byte(ProbeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if ok, message := checkPathTest(pathTestWire{ID: "id", Path: dir, Write: true}); ok ||
		message != "This worker can't write "+dir+"." {
		t.Errorf("a folder it cannot write = %v %q", ok, message)
	}
}
