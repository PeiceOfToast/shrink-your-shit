// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package fsx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFolderInside: only a real folder under the point, reached without a link or "..", passes; the
// point itself is a folder inside its own mount. A link is refused even when it points back inside.
func TestFolderInside(t *testing.T) {
	point := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(point, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(point, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(point, "notes.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkInside := filepath.Join(point, "inside-link")
	if err := os.Symlink(filepath.Join(point, "in"), linkInside); err != nil {
		t.Skipf("this host will not make a link: %v", err)
	}
	linkOut := filepath.Join(point, "out-link")
	if err := os.Symlink(outside, linkOut); err != nil {
		t.Fatal(err)
	}
	// A folder reached through a link: the link is a component, not the last name.
	if err := os.Mkdir(filepath.Join(outside, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"the point itself", point, true},
		{"a folder", filepath.Join(point, "a"), true},
		{"a nested folder", filepath.Join(point, "a", "b"), true},
		{"a folder named .. that stays inside", filepath.Join(point, "a", "..", "a"), true},
		{"a plain file", file, false},
		{"nothing there", filepath.Join(point, "missing"), false},
		{"outside the point", outside, false},
		{"up out of the point", filepath.Join(point, "..", filepath.Base(outside)), false},
		{"a link to another folder inside", linkInside, false},
		{"a link out of the mount", linkOut, false},
		{"a folder reached through a link", filepath.Join(linkOut, "deep"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FolderInside(point, c.path); got != c.want {
				t.Fatalf("FolderInside(%q, %q) = %v, want %v", point, c.path, got, c.want)
			}
		})
	}
	if FolderInside("", filepath.Join(point, "a")) {
		t.Error("an empty point passed; a share with no mount has no folder inside it")
	}
	if FolderInside(point, "") {
		t.Error("an empty path passed")
	}
}

// TestFolderInsideWithinIsBounded: a check that does not answer is refused when the limit passes, and
// the caller gets its answer without waiting for the file system (risk 2, the #912 lesson).
func TestFolderInsideWithinIsBounded(t *testing.T) {
	saved := folderReal
	t.Cleanup(func() { folderReal = saved })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	folderReal = func(path string) (string, error) {
		<-release
		return saved(path)
	}

	start := time.Now()
	inside := FolderInsideWithin(context.Background(), t.TempDir(), t.TempDir(), 50*time.Millisecond)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("FolderInsideWithin took %v; it must stop waiting at its limit", took)
	}
	if inside {
		t.Fatal("a folder that did not answer inside the limit was not refused")
	}
}
