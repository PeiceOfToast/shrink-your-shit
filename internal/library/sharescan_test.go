// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// newShareScanTest is a scan test whose library lives on a share: point is the mount point the
// table lists as live, and the library watches point/sub.
func newShareScanTest(t *testing.T) (*scanTest, *mountTable, string) {
	t.Helper()
	point := t.TempDir()
	sub := filepath.Join(point, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	mnt := newMountTable(t)
	mnt.set(point)
	st := newScanTestAt(t, sub)
	shareID := addShareRow(t, st.db, "nas", "nas.local/video", point)
	if err := st.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE libraries SET share_id = ? WHERE id = ?`, shareID, st.lib.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	st.lib = lib
	st.c.Bus = st.events
	return st, mnt, point
}

// TestUnmountedShareMarksNothingGone covers L-SCAN-3 for a share: umount -l takes the mount's line
// out of the table while its folder stays behind, so the folder looks empty. The scan must not walk
// it, must not mark a file gone, must keep the last scan, and marks the library down with the drop
// time (S3-7 §3).
func TestUnmountedShareMarksNothingGone(t *testing.T) {
	st, mnt, _ := newShareScanTest(t)
	st.write("a.mkv", "0123456789")
	st.write("b.mkv", "0123456789")
	st.run()
	wantQueued(t, st.queue.names(), "a.mkv", "b.mkv")
	before := st.lastScan()
	if before == nil {
		t.Fatal("the first scan kept no summary")
	}

	mnt.set() // umount -l: no line for the point any more, its folder is still there
	res := st.run()
	if res.Found != 0 || res.Gone != 0 || res.Queued != 0 {
		t.Fatalf("result = %+v, want nothing walked, gone or queued", res)
	}
	if f := st.row("a.mkv"); f.State != Queued {
		t.Errorf("row state = %q, want the old state kept", f.State)
	}
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.LastScan == nil || !lib.LastScan.At.Equal(before.At) {
		t.Errorf("last scan = %+v, want the first scan's %v kept", lib.LastScan, before.At)
	}
	if !lib.SharePaused || lib.ShareDownAt == nil || !lib.ShareDownAt.Equal(testNow()) {
		t.Errorf("library = %+v, want the share pause set at %v", lib, testNow())
	}
	if n := len(st.events.ofKind(events.KindShareDown)); n != 1 {
		t.Errorf("%d share.down events, want 1", n)
	}
}

// TestMissingFolderMarksNothingGoneAndKeepsLastScan: a share whose point answers but whose subfolder
// is gone is not an empty library. The scan fails visibly, nothing is marked gone, the last scan
// stands, and the library is not put on the share pause (the share itself is fine).
func TestMissingFolderMarksNothingGoneAndKeepsLastScan(t *testing.T) {
	st, _, _ := newShareScanTest(t)
	st.write("a.mkv", "0123456789")
	st.run()
	before := st.lastScan()
	if before == nil {
		t.Fatal("the first scan kept no summary")
	}
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(st.dir); err != nil {
		t.Fatal(err)
	}

	res, err := st.scanner.Scan(context.Background(), lib)
	if err == nil {
		t.Fatal("a missing subfolder scanned without an error")
	}
	if res.Gone != 0 {
		t.Errorf("result = %+v, want nothing gone", res)
	}
	if f := st.row("a.mkv"); f.State != Queued {
		t.Errorf("row state = %q, want the old state kept", f.State)
	}
	after, err := st.c.GetLibrary(context.Background(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.LastScan == nil || !after.LastScan.At.Equal(before.At) {
		t.Errorf("last scan = %+v, want the first scan's %v kept", after.LastScan, before.At)
	}
	if after.SharePaused {
		t.Error("the library was put on the share pause; only its subfolder is missing")
	}
}

// TestShareDroppedDuringTheWalkMarksNothingGone: the share is asked again after the walk, before
// the catalog is believed. A mount detached mid-walk leaves an empty-looking folder, so without
// the second look the scan would mark every file gone (S3-7 §3, risk 1).
func TestShareDroppedDuringTheWalkMarksNothingGone(t *testing.T) {
	st, _, point := newShareScanTest(t)
	st.write("a.mkv", "0123456789")

	saved := mountInfoSource
	t.Cleanup(func() { mountInfoSource = saved })
	root := "25 1 8:1 / / rw,relatime shared:0 - ext4 /dev/sda1 rw\n"
	share := "36 25 0:32 / " + escapeMountField(point) + " rw,relatime shared:1 - nfs4 nas:/export rw,vers=4.2\n"
	var reads int
	mountInfoSource = func() (io.ReadCloser, error) {
		reads++
		if reads == 1 { // the scan's first look: the share is live
			return io.NopCloser(strings.NewReader(root + share)), nil
		}
		return io.NopCloser(strings.NewReader(root)), nil // and then the mount goes
	}

	// The scan finds its file in the walk, so the catalog would queue it and record the scan — if the
	// second look did not stop it first.
	res := st.run()
	if res.Gone != 0 || res.Queued != 0 {
		t.Fatalf("result = %+v, want nothing gone or queued from a scan the share left", res)
	}
	if reads < 2 {
		t.Fatalf("the mount table was read %d times, want once before the walk and once after", reads)
	}
	files, err := st.c.Files(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("files = %+v, want none recorded by a scan the share left", files)
	}
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.LastScan != nil {
		t.Errorf("last scan = %+v, want none written", lib.LastScan)
	}
	if !lib.SharePaused || lib.ShareDownAt == nil {
		t.Errorf("library = %+v, want the share pause set", lib)
	}
	if n := len(st.events.ofKind(events.KindShareDown)); n != 1 {
		t.Errorf("%d share.down events, want 1", n)
	}
}

// TestShareFolderSwappedForALinkMarksNothingGone: the share's server can replace the subfolder with a
// link out of the mount after the library was added. The scan asks the same folder rule before it
// walks, so the link is refused: nothing outside the mount is walked, nothing is marked gone, the
// last scan stands, and the scan fails visibly. The share itself did not drop, so its pause and drop
// time are left alone (risk 1).
func TestShareFolderSwappedForALinkMarksNothingGone(t *testing.T) {
	st, _, _ := newShareScanTest(t)
	st.write("a.mkv", "0123456789")
	st.run()
	before := st.lastScan()
	if before == nil {
		t.Fatal("the first scan kept no summary")
	}

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.mkv"), []byte("outside-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(st.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, st.dir); err != nil {
		t.Skipf("this host will not make a link: %v", err)
	}

	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.scanner.Scan(context.Background(), lib)
	if err == nil {
		t.Fatal("a folder swapped for a link scanned without an error")
	}
	if res.Found != 0 || res.Gone != 0 || res.Queued != 0 {
		t.Fatalf("result = %+v, want nothing walked, gone or queued", res)
	}
	if f := st.row("a.mkv"); f.State != Queued {
		t.Errorf("row state = %q, want the old state kept", f.State)
	}
	if queued := st.queue.names(); len(queued) != 1 || queued[0] != "a.mkv" {
		t.Errorf("queued = %v, want only the first scan's a.mkv; nothing outside the mount is queued", queued)
	}
	after, err := st.c.GetLibrary(context.Background(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.LastScan == nil || !after.LastScan.At.Equal(before.At) {
		t.Errorf("last scan = %+v, want the first scan's %v kept", after.LastScan, before.At)
	}
	if after.SharePaused || after.ShareDownAt != nil {
		t.Errorf("library = %+v, want no share pause: the share answered, only its folder is refused", after)
	}
	// The refusal is a scan line like every other (dev-review of #955): it must name the library source,
	// or the System log shows it blank and no filter finds it.
	refusal := st.events.ofKind(events.KindError)
	if len(refusal) != 1 || refusal[0].Source != "library" ||
		!strings.Contains(refusal[0].Message, "not a folder inside the share any more") {
		t.Errorf("refusal events = %+v, want one naming the refused folder with the library source", refusal)
	}
}

// TestShareBackClearsTheStalePause: a scan that finds the point answering again clears a pause an
// earlier drop left, then scans the library as usual (the person's own pause is not its business).
func TestShareBackClearsTheStalePause(t *testing.T) {
	st, mnt, point := newShareScanTest(t)
	st.write("a.mkv", "0123456789")
	mnt.set()
	st.run() // the share is down: nothing scanned
	lib, err := st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !lib.SharePaused {
		t.Fatal("the first scan did not put the library on the share pause")
	}

	mnt.set(point) // the same point, mounted again
	res := st.run()
	if res.Queued != 1 {
		t.Fatalf("result = %+v, want the file queued after the share came back", res)
	}
	lib, err = st.c.GetLibrary(context.Background(), st.lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lib.SharePaused || lib.ShareDownAt != nil {
		t.Errorf("library = %+v, want the share pause cleared", lib)
	}
	if n := len(st.events.ofKind(events.KindShareUp)); n != 1 {
		t.Errorf("%d share.up events, want 1", n)
	}
}
