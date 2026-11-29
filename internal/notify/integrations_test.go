// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeArr is a Sonarr or Radarr answering the status and root folder calls, with the key it expects.
func fakeArr(t *testing.T, key string, folders ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/system/status":
			_, _ = w.Write([]byte(`{"version":"4.0.1"}`))
		case "/api/v3/rootfolder":
			var out []map[string]string
			for _, f := range folders {
				out = append(out, map[string]string{"path": f})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newIntegration(t *testing.T, s *Store, in NewIntegration) Integration {
	t.Helper()
	it, err := s.CreateIntegration(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// Create refuses each bad input with its own code, and saves nothing.
func TestCreateRefusesBadInput(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	cases := map[string]struct {
		in   NewIntegration
		code string
	}{
		"bad kind":     {NewIntegration{Kind: "ftp", URL: "http://x", APIKey: "k"}, "invalid_kind"},
		"ftp URL":      {NewIntegration{Kind: KindSonarr, URL: "ftp://x", APIKey: "k"}, "invalid_url"},
		"URL no host":  {NewIntegration{Kind: KindSonarr, URL: "http://", APIKey: "k"}, "invalid_url"},
		"no key":       {NewIntegration{Kind: KindSonarr, URL: "http://x"}, "missing_key"},
		"relative map": {NewIntegration{Kind: KindSonarr, URL: "http://x", APIKey: "k", PathMappings: []PathMapping{{TheirPath: "tv", OurPath: "/m"}}}, "invalid_mapping"},
	}
	for name, c := range cases {
		_, err := s.CreateIntegration(ctx, c.in)
		var inv InvalidIntegration
		if !errors.As(err, &inv) || inv.Code != c.code {
			t.Errorf("%s: err = %v, want code %s", name, err, c.code)
		}
	}
	if list, _ := s.ListIntegrations(ctx); len(list) != 0 {
		t.Errorf("refused creates left %d rows", len(list))
	}
}

// The key is never in a list, and the list says only that one is saved.
func TestKeyIsNeverInTheList(t *testing.T) {
	s, _ := newStore(t)
	newIntegration(t, s, NewIntegration{Kind: KindRadarr, URL: "http://radarr.local:7878", APIKey: "SECRET-KEY-123"})
	list, err := s.ListIntegrations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "SECRET-KEY-123") {
		t.Errorf("the key appears in the list: %s", raw)
	}
	if len(list) != 1 || !list[0].HasKey || list[0].Name != "Radarr" {
		t.Errorf("list = %+v, want one Radarr with hasKey and the kind's name", list)
	}
}

// An update without a key keeps the saved one, and a test by id still passes.
func TestUpdateWithoutKeyKeepsIt(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	srv := fakeArr(t, "good", "/tv")
	it := newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good"})
	renamed := "Living room"
	up, err := s.UpdateIntegration(ctx, it.ID, IntegrationPatch{Name: &renamed})
	if err != nil {
		t.Fatal(err)
	}
	if up.Name != renamed || !up.HasKey {
		t.Fatalf("after a rename without a key: %+v", up)
	}
	res, err := s.TestIntegration(ctx, TestRequest{ID: it.ID}, nil)
	if err != nil || !res.OK {
		t.Fatalf("test by id after the rename = %+v, %v; want ok", res, err)
	}
}

// A Sonarr test reads the version and its root folders, maps them, and says the page's sentence.
func TestSonarrTestReadsVersionAndMappedFolders(t *testing.T) {
	s, _ := newStore(t)
	srv := fakeArr(t, "good", "/tv")
	mapping := []PathMapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}
	it := newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good", PathMappings: mapping})
	res, err := s.TestIntegration(context.Background(), TestRequest{ID: it.ID}, []string{"/mnt/media"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Message != "Connected to Sonarr 4.0.1." || res.Version == nil || *res.Version != "4.0.1" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Folders) != 1 || res.Folders[0].OurPath == nil || *res.Folders[0].OurPath != "/mnt/media/tv" || !res.Folders[0].InLibrary {
		t.Errorf("folders = %+v, want /tv mapped to /mnt/media/tv inside the library", res.Folders)
	}
}

// A wrong key is a 200 with ok false and the page's sentence, and the saved result is not changed.
func TestWrongKeySaysSo(t *testing.T) {
	s, _ := newStore(t)
	srv := fakeArr(t, "good")
	res, err := s.TestIntegration(context.Background(), TestRequest{Kind: KindSonarr, URL: srv.URL, APIKey: "bad"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Message != "Sonarr answered 401: the API key is wrong." {
		t.Errorf("result = %+v", res)
	}
}

// A redirect is not followed: the second address gets no request, and the key is not in the message.
func TestRedirectNeverCarriesTheKey(t *testing.T) {
	s, _ := newStore(t)
	var hits atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(second.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(first.Close)
	res, err := s.TestIntegration(context.Background(), TestRequest{Kind: KindSonarr, URL: first.URL, APIKey: "SECRET-KEY-456"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Message, "redirect") || strings.Contains(res.Message, "SECRET-KEY-456") {
		t.Errorf("result = %+v, want a redirect sentence without the key", res)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the redirect target got %d requests; it must get none", n)
	}
}

// An unreachable host is named by host only, with its port.
func TestUnreachableNamesTheHostOnly(t *testing.T) {
	s, _ := newStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close()
	res, _ := s.TestIntegration(context.Background(), TestRequest{Kind: KindRadarr, URL: addr + "/some/path", APIKey: "k"}, nil)
	host := strings.TrimPrefix(addr, "http://")
	if res.OK || res.Message != "Could not reach "+host+"." {
		t.Errorf("result = %+v, want 'Could not reach %s.'", res, host)
	}
}

// A test that gets no answer in time says so with the page's sentence.
func TestSlowAppSaysItDidNotAnswer(t *testing.T) {
	s, _ := newStore(t)
	old := probeTimeout
	probeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { probeTimeout = old })
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	t.Cleanup(slow.Close)
	res, _ := s.TestIntegration(context.Background(), TestRequest{Kind: KindSonarr, URL: slow.URL, APIKey: "k"}, nil)
	if res.OK || res.Message != "Sonarr didn't answer in 60 s." {
		t.Errorf("result = %+v", res)
	}
}

// Plex: the test sends the token and reads the sections, and keeps three parts of the version.
func TestPlexTestSendsTheTokenAndReadsSections(t *testing.T) {
	s, _ := newStore(t)
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("X-Plex-Token"))
		if r.Header.Get("X-Plex-Token") != "tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/identity":
			_, _ = w.Write([]byte(`<MediaContainer version="1.41.3.9314-a0bfb8370"/>`))
		case "/library/sections":
			_, _ = w.Write([]byte(`<MediaContainer><Directory key="1"><Location path="/data/movies"/></Directory></MediaContainer>`))
		}
	}))
	t.Cleanup(srv.Close)
	res, err := s.TestIntegration(context.Background(), TestRequest{Kind: KindPlex, URL: srv.URL, APIKey: "tok"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Message != "Connected to Plex 1.41.3." || len(res.Folders) != 1 || res.Folders[0].TheirPath != "/data/movies" {
		t.Errorf("result = %+v", res)
	}
	if len(tokens) != 2 || tokens[0] != "tok" || tokens[1] != "tok" {
		t.Errorf("token headers = %v, want the token on both calls", tokens)
	}
}

// Jellyfin: the test sends the MediaBrowser header on both calls and reads the libraries.
func TestJellyfinTestSendsTheMediaBrowserHeader(t *testing.T) {
	s, _ := newStore(t)
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != `MediaBrowser Token="key1"` {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/System/Info":
			_, _ = w.Write([]byte(`{"Version":"10.10.3"}`))
		case "/Library/VirtualFolders":
			_, _ = w.Write([]byte(`[{"Name":"Movies","Locations":["/data/movies"]}]`))
		}
	}))
	t.Cleanup(srv.Close)
	res, err := s.TestIntegration(context.Background(), TestRequest{Kind: KindJellyfin, URL: srv.URL, APIKey: "key1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Message != "Connected to Jellyfin 10.10.3." || len(res.Folders) != 1 || res.Folders[0].TheirPath != "/data/movies" {
		t.Errorf("result = %+v", res)
	}
	if len(auth) != 2 {
		t.Errorf("calls = %d, want 2", len(auth))
	}
}

// A mapping applies to its folder and what is inside it, never to a folder that only shares a name prefix; the
// longest mapping wins.
func TestPathMappingRespectsTheBoundary(t *testing.T) {
	m := []PathMapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}
	if got, ok := toOurs("/tv/X.mkv", m); !ok || got != "/mnt/media/tv/X.mkv" {
		t.Errorf("/tv/X.mkv = %q, %v", got, ok)
	}
	if _, ok := toOurs("/tv2/X.mkv", m); ok {
		t.Errorf("/tv2 is outside /tv but was mapped")
	}
	two := []PathMapping{{TheirPath: "/data", OurPath: "/mnt/data"}, {TheirPath: "/data/tv", OurPath: "/mnt/tv"}}
	if got, _ := toOurs("/data/tv/X.mkv", two); got != "/mnt/tv/X.mkv" {
		t.Errorf("the longest mapping must win: got %q", got)
	}
}

// Delete removes once; a second delete and an update after it are not found.
func TestDeleteAndNotFound(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	it := newIntegration(t, s, NewIntegration{Kind: KindPlex, URL: "http://plex:32400", APIKey: "k"})
	if err := s.DeleteIntegration(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteIntegration(ctx, it.ID); !errors.Is(err, ErrIntegrationNotFound) {
		t.Errorf("second delete = %v, want not found", err)
	}
	name := "x"
	if _, err := s.UpdateIntegration(ctx, it.ID, IntegrationPatch{Name: &name}); !errors.Is(err, ErrIntegrationNotFound) {
		t.Errorf("update after delete = %v, want not found", err)
	}
}

// The plex version keeps its first three dotted parts; an empty one stays empty.
func TestPlexVersionKeepsThreeParts(t *testing.T) {
	for in, want := range map[string]string{"1.41.3.9314-a0bfb8370": "1.41.3", "1.40.0": "1.40.0", "": ""} {
		if got := plexVersion(in); got != want {
			t.Errorf("plexVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// A key pasted with a trailing newline is saved without it, as an update already does: otherwise every request carries
// the newline in its header and fails, and the person reads that as a wrong key (#986 review).
func TestCreateTrimsThePastedKey(t *testing.T) {
	s, _ := newStore(t)
	srv := fakeArr(t, "good", "/tv")
	it := newIntegration(t, s, NewIntegration{Kind: KindSonarr, URL: srv.URL, APIKey: "good\n"})
	res, err := s.TestIntegration(context.Background(), TestRequest{ID: it.ID}, nil)
	if err != nil || !res.OK {
		t.Fatalf("test by id after creating with \"good\\n\" = %+v, %v; want ok (the key saved as \"good\")", res, err)
	}
}

// Windows paths compare as the same folder however their separators are written and whatever the drive letter's case.
func TestWindowsPathsMapAcrossSeparatorsAndDriveLetters(t *testing.T) {
	win := []PathMapping{{TheirPath: `D:\tv`, OurPath: "/mnt/tv"}}
	for _, p := range []string{"d:/tv/Show/x.mkv", `D:\tv\Show\x.mkv`, `d:\tv\Show\x.mkv`} {
		if got, ok := toOurs(p, win); !ok || got != "/mnt/tv/Show/x.mkv" {
			t.Errorf("toOurs(%q) = %q, %v; want /mnt/tv/Show/x.mkv", p, got, ok)
		}
	}
	if _, ok := toOurs(`D:\tv2\x.mkv`, win); ok {
		t.Errorf(`D:\tv2 is outside D:\tv but was mapped`)
	}
	ours := []PathMapping{{TheirPath: "/tv", OurPath: `E:\Media\TV`}}
	if got, ok := toOurs("/tv/Show/x.mkv", ours); !ok || got != `E:\Media\TV\Show\x.mkv` {
		t.Errorf("into a Windows folder = %q, %v; want backslashes", got, ok)
	}
	if !under(`C:\Movies\Film`, "c:/Movies") {
		t.Errorf("a drive path under a lower-case drive folder did not match")
	}
	// A mapping whose own their-side folder ends in a separator (D:\tv\ or /data/) still maps what is under it.
	for _, tc := range []struct{ their, p, want string }{
		{`D:\tv\`, `D:\tv\Show\x.mkv`, "/mnt/tv/Show/x.mkv"},
		{"/data/", "/data/tv/x.mkv", "/mnt/tv/tv/x.mkv"},
	} {
		got, ok := toOurs(tc.p, []PathMapping{{TheirPath: tc.their, OurPath: "/mnt/tv"}})
		if !ok || got != tc.want {
			t.Errorf("TheirPath %q: toOurs(%q) = %q, %v; want %q", tc.their, tc.p, got, ok, tc.want)
		}
	}
	// A folder typed with a trailing backslash (review2 of 1831a58f): no "\/" in the result, and it is in the library.
	trailing := []PathMapping{{TheirPath: "/data", OurPath: `C:\Media\`}}
	got, ok := toOurs("/data/tv", trailing)
	if !ok || got != `C:\Media\tv` || !under(got, `C:\Media`) {
		t.Errorf("into C:\\Media\\ = %q, %v (under C:\\Media: %v); want C:\\Media\\tv inside it", got, ok, under(got, `C:\Media`))
	}
}
