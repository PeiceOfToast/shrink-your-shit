// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package library

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// mountTable is a mount table a test changes: set makes exactly the given points live mounts.
type mountTable struct {
	mu     sync.Mutex
	points []string
}

// newMountTable replaces the mount table for one test and puts the real one back afterwards.
func newMountTable(t *testing.T) *mountTable {
	t.Helper()
	m := &mountTable{}
	saved := mountInfoSource
	t.Cleanup(func() { mountInfoSource = saved })
	mountInfoSource = func() (io.ReadCloser, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		// A real table is never empty: the root is always mounted. Without a root line an empty
		// table would read as no table at all and the stat alone would decide.
		table := strings.Builder{}
		table.WriteString("25 1 8:1 / / rw,relatime shared:0 - ext4 /dev/sda1 rw\n")
		for i, p := range m.points {
			fmt.Fprintf(&table, "%d 25 0:%d / %s rw,relatime shared:1 - nfs4 nas:/export rw,vers=4.2\n", 36+i, 32+i, escapeMountField(p))
		}
		return io.NopCloser(strings.NewReader(table.String())), nil
	}
	return m
}

func (m *mountTable) set(points ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.points = append([]string(nil), points...)
}

// escapeMountField writes a point the way the kernel writes it in the mount table: a backslash as \134, a space as
// \040, a tab and a newline likewise. A test on Windows builds its points from a path full of backslashes, and
// written raw the table reads back as a different point (CI windows-latest, #941).
func escapeMountField(p string) string {
	if !strings.ContainsAny(p, " \t\n\\") {
		return p
	}
	return strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`).Replace(p)
}

// TestTheMountTableFixtureReadsBackAsItWasWritten: the fake table escapes a point as the kernel does, so
// ParseMountInfo answers the point the test asked for — a Windows path included, spaces and all.
func TestTheMountTableFixtureReadsBackAsItWasWritten(t *testing.T) {
	mnt := newMountTable(t)
	point := `C:\Users\RUNNER~1\AppData\Local\Temp\Test 1\001`
	mnt.set(point)
	r, err := mountInfoSource()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mounts, err := ParseMountInfo(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range mounts {
		if m.Point == point {
			return
		}
	}
	t.Fatalf("the table read back %+v; want a line whose point is %q", mounts, point)
}

// addShareRow inserts a share the way the share store would, pointing at point, and answers its id.
func addShareRow(t *testing.T, db *store.DB, name, address, point string) int64 {
	t.Helper()
	var id int64
	err := db.Tx(context.Background(), func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`INSERT INTO shares (name, type, address, point, connected, created) VALUES (?, 'nfs', ?, ?, 1, 0)`,
			name, address, point)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		t.Fatalf("add the share: %v", err)
	}
	return id
}

// TestShareDownPredicate covers the one share predicate (S3-7 §3): the point must answer as a real
// folder and the mount table must still have a line for it. A point that is a link is never
// followed (#934): the check cannot be aimed at another folder.
func TestShareDownPredicate(t *testing.T) {
	mnt := newMountTable(t)
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "share")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("this host will not make a link: %v", err)
	}
	noRead := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(noRead, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(noRead, 0o755) })
	if os.Geteuid() == 0 {
		t.Log("running as root: the unreadable-point case will pass for the wrong reason")
	}

	cases := []struct {
		name   string
		point  string
		mounts []string
		want   bool
	}{{
		name: "a live mount answers", point: real, mounts: []string{real}, want: false,
	}, {
		name: "the point is not the mount table's", point: real, want: true,
	}, {
		name: "the point is gone", point: real + "/missing", mounts: []string{real}, want: true,
	}, {
		name: "a link is never followed", point: link, mounts: []string{link}, want: true,
	}, {
		name: "the link's target does not stand in for it", point: link, mounts: []string{real}, want: true,
	}, {
		name: "an empty point is down", point: "", mounts: []string{real}, want: true,
	}, {
		name: "a permission refusal is not a drop", point: noRead, mounts: []string{noRead}, want: false,
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mnt.set(c.mounts...)
			if got := ShareDown(c.point); got != c.want {
				t.Fatalf("ShareDown(%q) = %v, want %v", c.point, got, c.want)
			}
		})
	}

	t.Run("no mount table falls back to the stat", func(t *testing.T) {
		saved := mountInfoSource
		t.Cleanup(func() { mountInfoSource = saved })
		mountInfoSource = func() (io.ReadCloser, error) { return nil, os.ErrNotExist }
		if got := ShareDown(real); got {
			t.Fatalf("ShareDown = true on a computer with no mount table and a folder that answers")
		}
	})
}

// TestShareDownWithinIsBounded: a point whose stat hangs is taken as down when the limit passes,
// and the caller gets its answer without waiting for the stat (risk 2, the #912 lesson).
func TestShareDownWithinIsBounded(t *testing.T) {
	saved := statMountPoint
	release := make(chan struct{})
	finished := make(chan struct{})
	probed := false
	// The probe goroutine is abandoned when the limit passes, so it can still be running as the test ends. It says
	// when it has finished, and the global goes back only after that: a goroutine that runs late must not read it
	// while its owner writes it (#912's lesson, CI -race). It answers "not there" so it cannot go on to read the
	// mount table, which the next test may replace. A test that stopped before the probe started has nothing to wait
	// for.
	t.Cleanup(func() {
		close(release)
		if probed {
			<-finished
		}
		statMountPoint = saved
	})
	statMountPoint = func(string) (os.FileInfo, error) {
		<-release
		defer close(finished)
		return nil, os.ErrNotExist
	}

	start := time.Now()
	probed = true
	down := ShareDownWithin(context.Background(), t.TempDir(), 50*time.Millisecond)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("ShareDownWithin took %v; it must stop waiting at its limit", took)
	}
	if !down {
		t.Fatal("a point that did not answer inside the limit was not taken as down")
	}
}

// TestMarkShareDownAndUpKeepThePersonsPause: the share pause and the person's pause are two facts.
// Marking a share down sets the share pause and the drop time once, leaving the person's pause
// alone; marking it up clears only the share pause (L-SCAN-7, S3-7 §4).
func TestSharePauseLeavesThePersonsPause(t *testing.T) {
	c, _ := newTestCatalog(t)
	bus := newEventRecorder(t)
	c.Bus = bus
	ctx := context.Background()
	dir := newFolder(t)
	shareID := addShareRow(t, c.db, "nas", "nas.local/video", dir)
	lib, err := c.AddLibrary(ctx, NewLibrary{Path: dir, ShareID: &shareID})
	if err != nil {
		t.Fatal(err)
	}
	paused := true
	if _, err := c.UpdateLibrary(ctx, lib.ID, Patch{Paused: &paused}); err != nil {
		t.Fatal(err)
	}

	at, err := c.MarkShareDown(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := testNow(); !at.Equal(want) {
		t.Fatalf("drop time = %v, want %v", at, want)
	}
	got, err := c.GetLibrary(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SharePaused || got.ShareDownAt == nil || !got.ShareDownAt.Equal(at) {
		t.Fatalf("library = %+v, want the share pause set at %v", got, at)
	}
	if !got.Paused {
		t.Fatal("the person's pause was cleared by a share that dropped")
	}
	if n := len(bus.ofKind(events.KindShareDown)); n != 1 {
		t.Fatalf("%d share.down events, want 1", n)
	}

	// A second look at the same drop keeps the first time and sends no second line.
	c.Now = func() time.Time { return testNow().Add(10 * time.Minute) }
	again, err := c.MarkShareDown(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Equal(at) {
		t.Fatalf("second drop time = %v, want the first %v", again, at)
	}
	if n := len(bus.ofKind(events.KindShareDown)); n != 1 {
		t.Fatalf("%d share.down events after a second look, want 1", n)
	}

	cleared, err := c.MarkShareUp(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !cleared {
		t.Fatal("MarkShareUp answered that it cleared nothing")
	}
	got, err = c.GetLibrary(ctx, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SharePaused || got.ShareDownAt != nil {
		t.Fatalf("library = %+v, want the share pause cleared", got)
	}
	if !got.Paused {
		t.Fatal("the person's pause was cleared when the share came back")
	}
	if n := len(bus.ofKind(events.KindShareUp)); n != 1 {
		t.Fatalf("%d share.up events, want 1", n)
	}
}

// TestResumeShareClearsOnlyThatSharesPause is the wrong-share refusal: a reconnect of one share
// resumes that share's libraries and no other's, and answers only the ones it resumed.
func TestResumeShareClearsOnlyThatSharesPause(t *testing.T) {
	c, _ := newTestCatalog(t)
	c.Bus = newEventRecorder(t)
	ctx := context.Background()
	firstDir, secondDir := newFolder(t), newFolder(t)
	firstID := addShareRow(t, c.db, "nas-a", "nas-a.local/video", firstDir)
	secondID := addShareRow(t, c.db, "nas-b", "nas-b.local/video", secondDir)
	first, err := c.AddLibrary(ctx, NewLibrary{Path: firstDir, ShareID: &firstID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.AddLibrary(ctx, NewLibrary{Path: secondDir, ShareID: &secondID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if _, err := c.MarkShareDown(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	resumed, err := c.ResumeShare(ctx, firstID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed) != 1 || resumed[0].ID != first.ID {
		t.Fatalf("resumed = %+v, want only the first share's library", resumed)
	}
	if got, _ := c.GetLibrary(ctx, first.ID); got.SharePaused {
		t.Fatal("the named share's library is still paused")
	}
	still, err := c.GetLibrary(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !still.SharePaused || still.ShareDownAt == nil {
		t.Fatalf("the other share's library = %+v; its pause must stay", still)
	}

	paused, err := c.SharePausedLibraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(paused) != 1 || paused[0].ID != second.ID {
		t.Fatalf("libraries waiting = %+v, want only the second share's", paused)
	}
}
