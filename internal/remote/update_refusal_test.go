//go:build linux

// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// An executable that is not a regular file is never replaced: a directory, a fifo and a link are refused before
// anything is downloaded, so nothing is renamed over them and no temp file is left beside them.
func TestAnUpdateRefusesAnExecutableThatIsNotAFile(t *testing.T) {
	skipOffLinux(t)
	body := []byte("NEW BUILD")
	cases := map[string]func(t *testing.T, path string){
		"a directory": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a fifo": func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a link to a directory": func(t *testing.T, path string) {
			target := filepath.Join(filepath.Dir(path), "target")
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			srv := buildServer(t, body, sha(body), "B", nil, nil)
			dir := t.TempDir()
			path := filepath.Join(dir, "syp")
			setup(t, path)
			c := &Client{Version: "A", Out: io.Discard}
			c.exe = func() (string, error) { return path, nil }
			_, restarts := oldBuild(t, c)
			c.exe = func() (string, error) { return path, nil }
			// Both update paths refuse it: the one between jobs and the version gate's.
			for label, run := range map[string]func() error{
				"the update between jobs": func() error { return c.swapBuild(context.Background(), srv.URL, "tok") },
				"the version gate":        func() error { return c.updateFromGate(context.Background(), srv.URL, "tok") },
			} {
				if err := run(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
					t.Fatalf("%s = %v; want the refusal that it is not a regular file", label, err)
				}
			}
			if len(*restarts) != 0 {
				t.Errorf("restart calls = %v; want none", *restarts)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".syp-update-") {
					t.Errorf("a temp file %s was left beside the executable", e.Name())
				}
			}
		})
	}
}
