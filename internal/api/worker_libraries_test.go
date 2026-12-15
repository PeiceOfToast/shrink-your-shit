// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// addTestLibrary adds a library folder and answers it.
func addTestLibrary(t *testing.T, e *env, name string) library.Library {
	t.Helper()
	lib, err := e.catalog.AddLibrary(context.Background(), library.NewLibrary{Name: name, Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// patchWorkerAs is any worker's settings PATCH, with the page's write headers.
func patchWorkerAs(e *env, cookie *http.Cookie, id, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPatch, "/api/v2/workers/"+id, body, write(withSession(cookie)), false)
}

// libraryEntry is one PATCH {libraries} entry, as the page sends it.
func libraryEntry(libraryID, workerPath, mode string) map[string]string {
	return map[string]string{"libraryId": libraryID, "workerPath": workerPath, "mode": mode}
}

// The Worker page's detail shows what a paired machine takes, where each folder is there, and which
// libraries it has not been shown yet; saving the list replaces it and clears the new ones.
func TestWorkerDetailShowsItsLibraries(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	w := pairWorker(t, e, cookie, "Den PC")
	movies := addTestLibrary(t, e, "Movies")
	tv := addTestLibrary(t, e, "TV")
	detailPath := "/api/v2/workers/" + w.WorkerID

	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, detailPath, &detail)
	if detail.Libraries == nil || len(detail.Libraries) != 0 {
		t.Fatalf("libraries before any save = %+v; want an empty list", detail.Libraries)
	}
	if len(detail.NewLibraries) != 2 || detail.NewLibraries[0].LibraryID != strconv.FormatInt(movies.ID, 10) ||
		detail.NewLibraries[0].Name != "Movies" || detail.NewLibraries[1].Name != "TV" {
		t.Errorf("newLibraries = %+v; want Movies and TV", detail.NewLibraries)
	}

	rec := patchWorkerAs(e, cookie, w.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(movies.ID, 10), "/mnt/movies", "read_write"),
		libraryEntry(strconv.FormatInt(tv.ID, 10), `D:\tv`, "read"),
	}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save the libraries = %d %s", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &detail)
	if len(detail.Libraries) != 2 {
		t.Fatalf("libraries after the save = %+v; want two", detail.Libraries)
	}
	l := detail.Libraries[0]
	if l.LibraryID != strconv.FormatInt(movies.ID, 10) || l.Name != "Movies" || l.ServerPath != movies.Path ||
		l.WorkerPath != "/mnt/movies" || l.Mode != "read_write" || l.Test.State != "untested" || l.Test.At != nil {
		t.Errorf("first library = %+v; want Movies at /mnt/movies, read_write, untested", l)
	}
	if got := detail.Libraries[1]; got.WorkerPath != `D:\tv` || got.Mode != "read" {
		t.Errorf("second library = %+v; want D:\\tv read", got)
	}
	if len(detail.NewLibraries) != 0 {
		t.Errorf("newLibraries after the save = %+v; want none", detail.NewLibraries)
	}

	// A library added after the save is the one that is new.
	home := addTestLibrary(t, e, "Home videos")
	e.getWorkerJSON(t, cookie, detailPath, &detail)
	if len(detail.NewLibraries) != 1 || detail.NewLibraries[0].LibraryID != strconv.FormatInt(home.ID, 10) ||
		detail.NewLibraries[0].Name != "Home videos" {
		t.Errorf("newLibraries = %+v; want only Home videos", detail.NewLibraries)
	}

	// The list the page saves is the whole list: an entry left out is no longer taken, and the new
	// libraries stay seen.
	rec = patchWorkerAs(e, cookie, w.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(tv.ID, 10), `D:\tv`, "read"),
	}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save a shorter list = %d %s", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &detail)
	if len(detail.Libraries) != 1 || detail.Libraries[0].LibraryID != strconv.FormatInt(tv.ID, 10) {
		t.Errorf("libraries after a shorter list = %+v; want only TV", detail.Libraries)
	}
	if len(detail.NewLibraries) != 0 {
		t.Errorf("newLibraries after saving = %+v; want none", detail.NewLibraries)
	}
}

// A list the page cannot store is refused with the entry that is wrong, and the worker keeps the list
// it had. This computer's worker takes every library, so a list for it is refused as before.
func TestPatchLibrariesRefusesWhatThePageShows(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	w := pairWorker(t, e, cookie, "Den PC")
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)

	refuse := func(name, body, message, field string) {
		t.Helper()
		rec := patchWorkerAs(e, cookie, w.WorkerID, body)
		code, got, raw := errorBody(t, rec)
		if rec.Code != http.StatusBadRequest || code != "invalid_setting" || got != message || raw["field"] != field {
			t.Errorf("%s = %d %s; want 400 invalid_setting %q field %q", name, rec.Code, rec.Body, message, field)
		}
	}
	refuse("an unknown library", mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry("9999", "/mnt/x", "read"),
	}}), "That library doesn't exist.", "libraries[0].libraryId")
	refuse("a folder that is not a full path", mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "movies/x", "read"),
	}}), "Enter the folder's full path on that machine.", "libraries[0].workerPath")
	refuse("the same library twice", mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "/mnt/a", "read"),
		libraryEntry(id, "/mnt/b", "read"),
	}}), "That library is on the list twice.", "libraries[1].libraryId")
	refuse("a mode the worker does not have", mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "/mnt/a", "write"),
	}}), "Pick read or read_write.", "libraries[0].mode")

	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/"+w.WorkerID, &detail)
	if detail.Libraries == nil || len(detail.Libraries) != 0 {
		t.Errorf("a refused list changed the worker's libraries: %+v", detail.Libraries)
	}
	if len(detail.NewLibraries) != 1 {
		t.Errorf("newLibraries after refused lists = %+v; want Movies still new", detail.NewLibraries)
	}

	rec := patchWorkerAs(e, cookie, "local", mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(id, "/mnt/a", "read"),
	}}))
	code, message, _ := errorBody(t, rec)
	if rec.Code != http.StatusConflict || code != "local_worker" || message != "This computer takes every library, at the same paths." {
		t.Errorf("a list for this computer = %d %s; want 409 local_worker", rec.Code, rec.Body)
	}
}

// The same folder and mode keep a passed test; a changed folder or mode goes back to untested.
func TestPatchLibrariesKeepsOnlyAProvenTest(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	w := pairWorker(t, e, cookie, "Den PC")
	movies := addTestLibrary(t, e, "Movies")
	id := strconv.FormatInt(movies.ID, 10)
	save := func(path, mode string) workerDetailJSON {
		t.Helper()
		rec := patchWorkerAs(e, cookie, w.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
			libraryEntry(id, path, mode),
		}}))
		if rec.Code != http.StatusOK {
			t.Fatalf("save %s %s = %d %s", path, mode, rec.Code, rec.Body)
		}
		var detail workerDetailJSON
		decodeInto(t, rec, &detail)
		if len(detail.Libraries) != 1 {
			t.Fatalf("libraries = %+v; want the one", detail.Libraries)
		}
		return detail
	}
	// prove passes a test the way the worker's answer does.
	prove := func() {
		t.Helper()
		p, err := e.remoteStore.StartTest(context.Background(), w.WorkerID, movies.ID, e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		if ended, err := e.remoteStore.EndTest(context.Background(), w.WorkerID, p.ID, remote.TestOK, "", e.clock.Now()); err != nil || !ended {
			t.Fatalf("end the test = %v, %v", ended, err)
		}
	}
	save("/mnt/movies", "read_write")
	prove()
	if got := save("/mnt/movies", "read_write").Libraries[0].Test; got.State != "ok" || got.At == nil {
		t.Errorf("the same mapping's test = %+v; want ok kept", got)
	}
	if got := save("/mnt/films", "read_write").Libraries[0].Test; got.State != "untested" || got.At != nil {
		t.Errorf("a moved folder's test = %+v; want untested", got)
	}
	prove()
	if got := save("/mnt/films", "read").Libraries[0].Test; got.State != "untested" || got.At != nil {
		t.Errorf("a mode change's test = %+v; want untested", got)
	}
}
