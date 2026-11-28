// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSameContentIgnoresTheTime: a file renamed into place on a share is checked by what it holds. The
// share's client reports the server's timestamp after the rename, a few milliseconds off the one it kept
// from the write, and the swap must not mistake that for a different file (S3-7, the real-mount proof).
func TestSameContentIgnoresTheTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(path, []byte("converted bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := identify(path)
	if err != nil {
		t.Fatal(err)
	}
	shifted := time.Unix(0, id.MTime).Add(-time.Millisecond)
	if err := os.Chtimes(path, shifted, shifted); err != nil {
		t.Fatal(err)
	}
	got, err := identify(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.MTime == id.MTime {
		t.Fatalf("the test did not move the mtime: %d", got.MTime)
	}
	if !sameContent(got, id) {
		t.Error("a few milliseconds on the mtime failed the content check")
	}
}

// TestSameContentComparesTheBytes: a file that only looks like the new one is refused, by its size and by
// its content.
func TestSameContentComparesTheBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(path, []byte("converted bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := identify(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("converted bytez"), 0o644); err != nil { // same size, different bytes
		t.Fatal(err)
	}
	if got, err := identify(path); err != nil || sameContent(got, id) {
		t.Errorf("same size, other bytes: sameContent = %v (err %v), want false", sameContent(got, id), err)
	}
	if err := os.WriteFile(path, []byte("converted bytes and more"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := identify(path); err != nil || sameContent(got, id) {
		t.Errorf("other size: sameContent = %v (err %v), want false", sameContent(got, id), err)
	}
}
