// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

//go:build unix

package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestUnreadableSubfolderKeepsItsFilesState: on a share whose point answers, a subfolder the scan
// cannot read makes the scan incomplete, so its files keep their state instead of being marked gone
// (L-SCAN-3). The share itself is fine, so the library is not put on the share pause.
func TestUnreadableSubfolderKeepsItsFilesState(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a folder with no permissions")
	}
	st, _, _ := newShareScanTest(t)
	st.write("top.mkv", "0123456789")
	st.write("locked/inner.mkv", "0123456789")
	st.run()
	wantQueued(t, st.queue.names(), "locked/inner.mkv", "top.mkv")

	locked := filepath.Join(st.dir, "locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	res := st.run()
	if res.Gone != 0 {
		t.Errorf("result = %+v, want nothing gone from an incomplete scan", res)
	}
	if f := st.row("locked/inner.mkv"); f.State != Queued {
		t.Errorf("row state = %q, want the old state kept", f.State)
	}
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.SharePaused {
		t.Error("the library was put on the share pause; the share answered, only a subfolder was unreadable")
	}
}
