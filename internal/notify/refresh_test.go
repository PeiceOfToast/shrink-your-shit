// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/pathmap"
)

// recordApp answers every call with the handler, and keeps each request's method, path, query and body.
type recordApp struct {
	mu   sync.Mutex
	reqs []string
}

func (a *recordApp) note(r *http.Request, body []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reqs = append(a.reqs, r.Method+" "+r.URL.RequestURI()+" "+string(body))
}

func (a *recordApp) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.reqs...)
}

func newRefresher(t *testing.T, s *Store) (*Refresher, *events.Bus) {
	t.Helper()
	bus, err := events.New(events.Options{Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close(context.Background()) })
	return NewRefresher(s, bus), bus
}

// Sonarr: a file in a series folder (after mapping) gets one RescanSeries for that series, and the instance is OK.
func TestSonarrRescansTheSeriesThatHoldsTheFile(t *testing.T) {
	s, _ := newStore(t)
	app := &recordApp{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		app.note(r, body)
		switch r.URL.Path {
		case "/api/v3/series":
			_, _ = w.Write([]byte(`[{"id":7,"title":"The Show","path":"/tv/The Show"}]`))
		case "/api/v3/command":
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	it := newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good",
		PathMappings: []PathMapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}})
	r, _ := newRefresher(t, s)
	r.RefreshFile(context.Background(), "/mnt/media/tv/The Show/s01e01.mkv")
	var command string
	for _, req := range app.all() {
		if strings.HasPrefix(req, "POST /api/v3/command") {
			command = req
		}
	}
	if !strings.Contains(command, `"name":"RescanSeries"`) || !strings.Contains(command, `"seriesId":7`) {
		t.Fatalf("requests = %v, want one RescanSeries for series 7", app.all())
	}
	got, _ := s.GetIntegration(context.Background(), it.ID)
	if got.LastOK == nil || !*got.LastOK {
		t.Errorf("the instance's last answer = %+v, want OK", got)
	}
	if got.LastMessage != "Sonarr rescanned The Show." {
		t.Errorf("last message = %q", got.LastMessage)
	}
}

// A file outside every mapping is not sent anywhere.
func TestFileOutsideEveryMappingIsNotSent(t *testing.T) {
	s, _ := newStore(t)
	app := &recordApp{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.note(r, nil)
	}))
	t.Cleanup(srv.Close)
	newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good",
		PathMappings: []PathMapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}})
	r, _ := newRefresher(t, s)
	r.RefreshFile(context.Background(), "/elsewhere/film.mkv")
	if n := len(app.all()); n != 0 {
		t.Errorf("a file outside every mapping made %d requests: %v", n, app.all())
	}
}

// Plex: the section whose folder holds the file's folder is refreshed at that folder.
func TestPlexRefreshesTheFilesFolderInItsSection(t *testing.T) {
	s, _ := newStore(t)
	app := &recordApp{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.note(r, nil)
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = w.Write([]byte(`<MediaContainer><Directory key="1" title="Home"><Location path="/data/movies"/></Directory></MediaContainer>`))
		case strings.HasPrefix(r.URL.Path, "/library/sections/1/refresh"):
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	newIntegration(t, s, NewIntegration{Kind: KindPlex, URL: srv.URL, APIKey: "tok",
		PathMappings: []PathMapping{{TheirPath: "/data/movies", OurPath: "/mnt/movies"}}})
	r, _ := newRefresher(t, s)
	r.RefreshFile(context.Background(), "/mnt/movies/Film/film.mkv")
	found := false
	for _, req := range app.all() {
		if strings.HasPrefix(req, "GET /library/sections/1/refresh?path=%2Fdata%2Fmovies%2FFilm") {
			found = true
		}
	}
	if !found {
		t.Errorf("requests = %v, want the refresh of section 1 at /data/movies/Film", app.all())
	}
}

// Jellyfin: the changed file's path is sent as a modified update, with the MediaBrowser header.
func TestJellyfinIsTold(t *testing.T) {
	s, _ := newStore(t)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/Library/Media/Updated" {
			got = string(body)
			if r.Header.Get("Authorization") != `MediaBrowser Token="key1"` {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	newIntegration(t, s, NewIntegration{Kind: KindJellyfin, URL: srv.URL, APIKey: "key1",
		PathMappings: []PathMapping{{TheirPath: "/data/movies", OurPath: "/mnt/movies"}}})
	r, _ := newRefresher(t, s)
	r.RefreshFile(context.Background(), "/mnt/movies/Film/film.mkv")
	var sent struct {
		Updates []struct {
			Path       string `json:"Path"`
			UpdateType string `json:"UpdateType"`
		} `json:"Updates"`
	}
	if err := json.Unmarshal([]byte(got), &sent); err != nil || len(sent.Updates) != 1 ||
		sent.Updates[0].Path != "/data/movies/Film/film.mkv" || sent.Updates[0].UpdateType != "Modified" {
		t.Errorf("update body = %s, want one Modified update for /data/movies/Film/film.mkv", got)
	}
}

// A failing app leaves the job alone (the refresh returns), records the failure, and writes one failing event for the
// streak and one recovery when it answers again, not one per call.
func TestFailingAppIsRecordedOnceAndRecovers(t *testing.T) {
	s, _ := newStore(t)
	ok := &struct{ good atomicBool }{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok.good.load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/api/v3/series":
			_, _ = w.Write([]byte(`[{"id":7,"title":"The Show","path":"/tv/The Show"}]`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	it := newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good",
		PathMappings: []PathMapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}})
	r, bus := newRefresher(t, s)
	ch, cancel := bus.Subscribe(events.Filter{})
	defer cancel()
	ctx := context.Background()
	file := "/mnt/media/tv/The Show/s01e01.mkv"
	r.RefreshFile(ctx, file)
	r.RefreshFile(ctx, file)
	failing, _ := s.GetIntegration(ctx, it.ID)
	if failing.FailingSince == nil || failing.LastOK == nil || *failing.LastOK {
		t.Fatalf("after two failures: %+v, want failingSince set and the last answer not OK", failing)
	}
	ok.good.store(true)
	r.RefreshFile(ctx, file)
	healthy, _ := s.GetIntegration(ctx, it.ID)
	if healthy.FailingSince != nil || healthy.LastOK == nil || !*healthy.LastOK {
		t.Fatalf("after recovery: %+v, want failingSince cleared and the last answer OK", healthy)
	}
	var failingEvents, recoveredEvents int
	deadline := time.After(2 * time.Second)
	for drained := false; !drained; {
		select {
		case e := <-ch:
			switch e.Code {
			case "integration.failing":
				failingEvents++
			case "integration.recovered":
				recoveredEvents++
			}
		case <-deadline:
			drained = true
		case <-time.After(100 * time.Millisecond):
			drained = true
		}
	}
	if failingEvents != 1 || recoveredEvents != 1 {
		t.Errorf("events: failing %d, recovered %d; want one of each, not one per call", failingEvents, recoveredEvents)
	}
}

// The queue never blocks: a full one drops the path.
func TestOfferDropsWhenTheQueueIsFull(t *testing.T) {
	r := NewRefresher(nil, nil)
	for i := 0; i < refreshQueue; i++ {
		if !r.Offer("/mnt/x") {
			t.Fatalf("offer %d refused before the queue was full", i)
		}
	}
	if r.Offer("/mnt/x") {
		t.Errorf("a full queue accepted another path")
	}
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (a *atomicBool) load() bool   { a.mu.Lock(); defer a.mu.Unlock(); return a.v }
func (a *atomicBool) store(v bool) { a.mu.Lock(); a.v = v; a.mu.Unlock() }

// Run returns only after its worker has stopped: cancelling the context ends it, and it does not hang.
func TestRunReturnsOnShutdown(t *testing.T) {
	s, _ := newStore(t)
	r, _ := newRefresher(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.Run(ctx)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
}

// A Windows folder on the app's side: a file on our side maps to backslashes there.
func TestFromOursWritesWindowsSeparatorsOnTheAppSide(t *testing.T) {
	got, ok := pathmap.FromOurs("/mnt/tv/Show/x.mkv", []PathMapping{{TheirPath: `D:\tv`, OurPath: "/mnt/tv"}})
	if !ok || got != `D:\tv\Show\x.mkv` {
		t.Errorf("fromOurs = %q, %v; want D:\\tv\\Show\\x.mkv", got, ok)
	}
}

// A mapping whose app folder is typed with a trailing backslash joins without a doubled separator.
func TestFromOursTrimsATrailingSeparatorOnTheAppSide(t *testing.T) {
	got, ok := pathmap.FromOurs("/mnt/tv/Show/x.mkv", []PathMapping{{TheirPath: `D:\tv\`, OurPath: "/mnt/tv"}})
	if !ok || got != `D:\tv\Show\x.mkv` {
		t.Errorf("fromOurs = %q, %v; want one separator between the folder and the rest", got, ok)
	}
}

// Plex is asked to refresh the file's folder, also when the paths are Windows paths: the folder is the part before the
// last separator, a slash or a backslash.
func TestPlexRefreshesTheFolderOfAWindowsFile(t *testing.T) {
	s, _ := newStore(t)
	var refreshPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/library/sections":
			_, _ = w.Write([]byte(`<MediaContainer><Directory key="2" title="Shows"><Location path="D:\tv\Show"/></Directory></MediaContainer>`))
		case strings.HasPrefix(r.URL.Path, "/library/sections/2/refresh"):
			refreshPath = r.URL.Query().Get("path")
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	newIntegration(t, s, NewIntegration{Kind: KindPlex, URL: srv.URL, APIKey: "tok",
		PathMappings: []PathMapping{{TheirPath: `D:\tv`, OurPath: "/mnt/tv"}}})
	r, _ := newRefresher(t, s)
	r.RefreshFile(context.Background(), "/mnt/tv/Show/x.mkv")
	if refreshPath != `D:\tv\Show` {
		t.Errorf("Plex was asked to refresh %q, want the folder D:\\tv\\Show", refreshPath)
	}
}
