// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// The share package is imported for its migration: the library catalog's path check reads the
// shares' pause, which these tests' library folders go through.
var _ = share.SafeOptions

// pairedWorker allows a new machine and answers its id.
func pairedWorker(t *testing.T, s *Store, name string) string {
	t.Helper()
	j, _ := joinPair(t, s, name, "10.0.0.9")
	id, err := s.Allow(context.Background(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// addLibrary adds a library folder and answers its id.
func addLibrary(t *testing.T, db *store.DB, name string) int64 {
	t.Helper()
	lib, err := library.NewCatalog(db).AddLibrary(context.Background(), library.NewLibrary{Name: name, Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return lib.ID
}

// A save replaces the whole list, and the detail carries the library's name and server folder.
func TestSaveLibrariesReplacesTheList(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies, tv := addLibrary(t, db, "Movies"), addLibrary(t, db, "TV")
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{
		{LibraryID: movies, WorkerPath: "/mnt/movies", Mode: ModeReadWrite},
		{LibraryID: tv, WorkerPath: "/mnt/tv", Mode: ModeRead},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Libraries(ctx, w)
	if err != nil || len(list) != 2 {
		t.Fatalf("libraries = %+v, %v; want two", list, err)
	}
	if list[0].Name != "Movies" || list[0].ServerPath == "" || list[0].WorkerPath != "/mnt/movies" ||
		list[0].Mode != ModeReadWrite || list[0].Test.State != TestUntested {
		t.Errorf("first library = %+v", list[0])
	}
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: tv, WorkerPath: "/mnt/tv", Mode: ModeRead}}); err != nil {
		t.Fatal(err)
	}
	if list, err = s.Libraries(ctx, w); err != nil || len(list) != 1 || list[0].LibraryID != tv {
		t.Errorf("after replacing the list = %+v, %v; want only the TV library", list, err)
	}
}

// The same folder and mode keep a passed test; any other change goes back to untested.
func TestSaveLibrariesKeepsOnlyAProvenMapping(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	save := func(path, mode string) {
		t.Helper()
		if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies, WorkerPath: path, Mode: mode}}); err != nil {
			t.Fatal(err)
		}
	}
	save("/mnt/movies", ModeReadWrite)
	p, err := s.StartTest(ctx, w, movies, c.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ended, err := s.EndTest(ctx, w, p.ID, TestOK, "", c.Now()); err != nil || !ended {
		t.Fatalf("end the test = %v, %v", ended, err)
	}
	state := func() string {
		t.Helper()
		list, err := s.Libraries(ctx, w)
		if err != nil || len(list) != 1 {
			t.Fatalf("libraries = %+v, %v", list, err)
		}
		return list[0].Test.State
	}
	save("/mnt/movies", ModeReadWrite)
	if got := state(); got != TestOK {
		t.Errorf("the same mapping's test = %q, want ok kept", got)
	}
	save("/mnt/films", ModeReadWrite)
	if got := state(); got != TestUntested {
		t.Errorf("a moved folder's test = %q, want untested", got)
	}
	save("/mnt/films", ModeRead)
	if got := state(); got != TestUntested {
		t.Errorf("a mode change's test = %q, want untested", got)
	}
}

// An unknown library, or the same one twice, is refused with the entry the page names.
func TestSaveLibrariesRefusesUnknownAndDouble(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	var invalid InvalidLibrary
	err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies + 99, WorkerPath: "/mnt/x", Mode: ModeRead}})
	if !errors.As(err, &invalid) || invalid.Field != "libraries[0].libraryId" || invalid.Message != "That library doesn't exist." {
		t.Errorf("an unknown library = %v", err)
	}
	err = s.SaveLibraries(ctx, w, []WantedLibrary{
		{LibraryID: movies, WorkerPath: "/mnt/a", Mode: ModeRead},
		{LibraryID: movies, WorkerPath: "/mnt/b", Mode: ModeRead},
	})
	if !errors.As(err, &invalid) || invalid.Field != "libraries[1].libraryId" {
		t.Errorf("the same library twice = %v", err)
	}
	if list, err := s.Libraries(ctx, w); err != nil || len(list) != 0 {
		t.Errorf("a refused save changed the list: %+v, %v", list, err)
	}
}

// A library is new until the worker's page saves a list; a library added after that is new again.
func TestNewLibrariesClearsWhenTheListIsSaved(t *testing.T) {
	s, db, _ := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	tv := addLibrary(t, db, "TV")
	newIDs := func() []int64 {
		t.Helper()
		list, err := s.NewLibraries(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]int64, 0, len(list))
		for _, l := range list {
			out = append(out, l.LibraryID)
		}
		return out
	}
	if got := newIDs(); len(got) != 2 {
		t.Fatalf("before any list = %v, want both libraries new", got)
	}
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies, WorkerPath: "/mnt/movies", Mode: ModeRead}}); err != nil {
		t.Fatal(err)
	}
	if got := newIDs(); len(got) != 0 {
		t.Errorf("just after saving = %v, want none new", got)
	}
	home := addLibrary(t, db, "Home videos")
	if got := newIDs(); len(got) != 1 || got[0] != home {
		t.Errorf("after adding a library = %v, want only the new one", got)
	}
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies, WorkerPath: "/mnt/movies", Mode: ModeRead}}); err != nil {
		t.Fatal(err)
	}
	if got := newIDs(); len(got) != 0 {
		t.Errorf("after saving again = %v, want none new", got)
	}
	_ = tv
}

// A test the worker does not answer inside the minute ends failed, and its probe is gone.
func TestPathTestExpiresAfterAMinute(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies, WorkerPath: "/mnt/movies", Mode: ModeReadWrite}}); err != nil {
		t.Fatal(err)
	}
	p, err := s.StartTest(ctx, w, movies, c.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !p.Write || p.ID == "" || p.ServerPath == "" || p.WorkerPath != "/mnt/movies" {
		t.Fatalf("probe = %+v", p)
	}
	if pending, err := s.PendingTests(ctx, w); err != nil || len(pending) != 1 || pending[0].ID != p.ID {
		t.Errorf("the worker's pending tests = %+v, %v; want the probe", pending, err)
	}
	if found, ok, err := s.ProbeByID(ctx, w, p.ID); err != nil || !ok || found.LibraryID != movies {
		t.Errorf("probe by id = %+v, %v, %v", found, ok, err)
	}
	c.Advance(PathTestTimeout + time.Second)
	// The sweep lists the probe to remove its markers before the test reads as ended, then ends it.
	due, err := s.ExpiringTests(ctx, w, c.Now().Add(-PathTestTimeout))
	if err != nil || len(due) != 1 || due[0].ID != p.ID {
		t.Fatalf("expiring = %+v, %v; want the probe before it is ended", due, err)
	}
	ended, err := s.ExpireTests(ctx, w, c.Now().Add(-PathTestTimeout), c.Now(), "The worker didn't answer within 60 s.")
	if err != nil || len(ended) != 1 || ended[0].LibraryID != movies {
		t.Fatalf("expire = %+v, %v", ended, err)
	}
	list, err := s.Libraries(ctx, w)
	if err != nil || len(list) != 1 {
		t.Fatalf("libraries = %+v, %v", list, err)
	}
	if list[0].Test.State != TestFailed || list[0].Test.Message != "The worker didn't answer within 60 s." || list[0].Test.At.IsZero() {
		t.Errorf("an expired test = %+v", list[0].Test)
	}
	if _, ok, err := s.ProbeByID(ctx, w, p.ID); err != nil || ok {
		t.Errorf("an expired probe still waits: %v, %v", ok, err)
	}
	if ended, err := s.ExpireTests(ctx, w, c.Now(), c.Now(), "x"); err != nil || len(ended) != 0 {
		t.Errorf("a second expire = %+v, %v; want nothing", ended, err)
	}
	if due, err := s.ExpiringTests(ctx, w, c.Now()); err != nil || len(due) != 0 {
		t.Errorf("after the expire, expiring = %+v, %v; want nothing", due, err)
	}
}

// The first answer ends the test; a second one changes nothing, and no probe is left for the worker.
func TestEndTestOnlyTheFirstAnswerCounts(t *testing.T) {
	s, db, c := newTestStore(t)
	ctx := context.Background()
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	if err := s.SaveLibraries(ctx, w, []WantedLibrary{{LibraryID: movies, WorkerPath: "/mnt/movies", Mode: ModeRead}}); err != nil {
		t.Fatal(err)
	}
	p, err := s.StartTest(ctx, w, movies, c.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ended, err := s.EndTest(ctx, w, p.ID, TestFailed, "This worker can't open /mnt/movies.", c.Now()); err != nil || !ended {
		t.Fatalf("end = %v, %v", ended, err)
	}
	if ended, err := s.EndTest(ctx, w, p.ID, TestOK, "", c.Now()); err != nil || ended {
		t.Errorf("a second answer = %v, %v; want it ignored", ended, err)
	}
	if pending, err := s.PendingTests(ctx, w); err != nil || len(pending) != 0 {
		t.Errorf("pending after the answer = %+v, %v; want none", pending, err)
	}
	list, _ := s.Libraries(ctx, w)
	if list[0].Test.State != TestFailed || list[0].Test.Message != "This worker can't open /mnt/movies." {
		t.Errorf("the test = %+v; want the first answer kept", list[0].Test)
	}
}

// A test of a library the worker does not take is refused.
func TestStartTestNeedsAMapping(t *testing.T) {
	s, db, c := newTestStore(t)
	w := pairedWorker(t, s, "Den PC")
	movies := addLibrary(t, db, "Movies")
	if _, err := s.StartTest(context.Background(), w, movies, c.Now()); !errors.Is(err, ErrNoMapping) {
		t.Errorf("a test with no mapping = %v, want ErrNoMapping", err)
	}
}
