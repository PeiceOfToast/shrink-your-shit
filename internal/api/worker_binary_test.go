// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// The build route serves this server's own executable to a paired worker, with its sha256 and version in headers.
func TestTheBuildRouteServesThisServersExecutableWithItsChecksum(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	path := "/api/worker/v2/binary?os=" + runtime.GOOS + "&arch=" + runtime.GOARCH
	rec := e.do(http.MethodGet, path, "", workerAuth(a.Token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("build = %d %s; want 200 for this server's own os and arch", rec.Code, rec.Body)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := rec.Header().Get("X-SYP-Sha256"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("X-SYP-Sha256 = %q; want the executable's sha256", got)
	}
	if got := rec.Header().Get("X-SYP-Version"); got == "" {
		t.Errorf("X-SYP-Version is empty; want the server's version")
	}
	if rec.Body.Len() != len(raw) {
		t.Errorf("the body is %d bytes; want the executable's %d", rec.Body.Len(), len(raw))
	}
}

// Another os or arch gets no_build, in the sentence the Workers page shows.
func TestTheBuildRouteAnswersNoBuildForAnotherPlatform(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=plan9&arch=mips", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusNotFound || !jsonHas(rec, `"no_build"`) || !jsonHas(rec, "This server has no build for plan9/mips.") {
		t.Fatalf("build for plan9/mips = %d %s; want 404 no_build with the sentence", rec.Code, rec.Body)
	}
}

// The route checks the token: no token is refused.
func TestTheBuildRouteNeedsAToken(t *testing.T) {
	e, _, _, _, _, _, _ := stagedSetup(t)
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os="+runtime.GOOS+"&arch="+runtime.GOARCH, "", nil, false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("build without a token = %d %s; want 401", rec.Code, rec.Body)
	}
}

// The version gate does not stop the build route: a worker on an older api level gets the build that lets it join.
func TestTheBuildRouteAllowsAGatedWorker(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	h := workerAuth(a.Token)
	h["X-SYP-Worker"] = "old-build; api=0"
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os="+runtime.GOOS+"&arch="+runtime.GOARCH, "", h, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("build for a worker the version gate refuses = %d %s; want 200", rec.Code, rec.Body)
	}
}

// A hello that carries a new self-update state tells the Workers page once; the same state again tells it nothing.
func TestAHelloWithANewUpdateStateTellsThePageOnce(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	workers, stop := e.bus.Subscribe(events.Filter{Kind: events.KindWorkerChanged})
	defer stop()
	body := mustJSON(t, map[string]any{"update": map[string]any{"state": "failed", "to": "2.0", "error": "checksum mismatch"}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body, workerAuth(a.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	nextLeaseEvent(t, workers, events.KindWorkerChanged)
	if d := workerDetailOf(t, e, cookie, a.WorkerID); d.Update == nil || d.Update.State != "failed" || d.Update.To != "2.0" {
		t.Fatalf("the worker's update = %+v; want failed to 2.0 on the page", d.Update)
	}
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body, workerAuth(a.Token), false); rec.Code != http.StatusOK {
		t.Fatalf("second hello = %d %s", rec.Code, rec.Body)
	}
	select {
	case ev := <-workers:
		t.Fatalf("the same state again told the page %+v; want no event", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// The update state a worker sends is checked before the server keeps it: an unknown state is dropped, to and error are
// clipped, and the time is when this server received the state, not the worker's clock.
func TestAnUpdateStateFromAWorkerIsChecked(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	hello := func(update map[string]any) {
		t.Helper()
		body := mustJSON(t, map[string]any{"update": update})
		if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body, workerAuth(a.Token), false); rec.Code != http.StatusOK {
			t.Fatalf("hello = %d %s", rec.Code, rec.Body)
		}
	}
	hello(map[string]any{"state": "rebooting", "to": "2.0", "at": "1999-01-01T00:00:00Z"})
	if d := workerDetailOf(t, e, cookie, a.WorkerID); d.Update != nil {
		t.Errorf("an unknown state was kept: %+v; want no update", d.Update)
	}
	long := strings.Repeat("v", 100)
	longErr := strings.Repeat("e", 400)
	hello(map[string]any{"state": "failed", "to": long, "error": longErr, "at": "1999-01-01T00:00:00Z"})
	d := workerDetailOf(t, e, cookie, a.WorkerID)
	if d.Update == nil {
		t.Fatal("the failed state was not kept")
	}
	if n := utf8.RuneCountInString(d.Update.To); n != 64 {
		t.Errorf("to = %d characters; want it clipped to 64", n)
	}
	if d.Update.Error == nil || utf8.RuneCountInString(*d.Update.Error) != 300 {
		t.Errorf("error = %v; want it clipped to 300 characters", d.Update.Error)
	}
	if want := e.clock.Now().UTC().Format(time.RFC3339); d.Update.At != want {
		t.Errorf("at = %q; want the server's receive time %q, not the worker's 1999 clock", d.Update.At, want)
	}
}

// The build route serves the build this process runs, the file it opened, not whatever is at the path now: a new build
// put in place without a restart must not be sent under this process's version.
func TestTheBuildRouteServesTheBuildThisProcessRuns(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	old := filepath.Join(t.TempDir(), "syp")
	if err := os.WriteFile(old, []byte("RUNNING BUILD"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := runningBuild
	runningBuild = func() (*os.File, error) { return os.Open(old) }
	t.Cleanup(func() { runningBuild = prev })
	path := "/api/worker/v2/binary?os=" + runtime.GOOS + "&arch=" + runtime.GOARCH
	rec := e.do(http.MethodGet, path, "", workerAuth(a.Token), false)
	if rec.Code != http.StatusOK || rec.Body.String() != "RUNNING BUILD" {
		t.Fatalf("build = %d %q; want the running build's bytes", rec.Code, rec.Body)
	}
	sum := sha256.Sum256([]byte("RUNNING BUILD"))
	if got := rec.Header().Get("X-SYP-Sha256"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("X-SYP-Sha256 = %q; want the running build's sha256", got)
	}
}

// The digest is recomputed when the file changes, even when its size stays the same and it is written in the same
// second: a stale checksum would send a build that does not match its header.
func TestTheBuildDigestIsRecomputedWhenTheFileChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "syp")
	if err := os.WriteFile(p, []byte("AAAA"), 0o755); err != nil {
		t.Fatal(err)
	}
	var d exeDigest
	digest := func() string {
		t.Helper()
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		sum, err := d.get(f)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	first := digest()
	if err := os.WriteFile(p, []byte("BBBB"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	second := digest()
	want := sha256.Sum256([]byte("BBBB"))
	if second == first || second != hex.EncodeToString(want[:]) {
		t.Errorf("digest after the change = %s; want the new file's sha256 (was %s)", second, first)
	}
}

// A worker with a wrong token, or one that has been removed, gets no build.
func TestTheBuildRouteRefusesAWrongOrRemovedWorker(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	path := "/api/worker/v2/binary?os=" + runtime.GOOS + "&arch=" + runtime.GOARCH
	if rec := e.do(http.MethodGet, path, "", workerAuth("not-a-token"), false); rec.Code != http.StatusUnauthorized {
		t.Errorf("build with a wrong token = %d %s; want 401", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodDelete, "/api/v2/workers/"+a.WorkerID, "", write(withSession(cookie)), false); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s; want 204", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodGet, path, "", workerAuth(a.Token), false); rec.Code != http.StatusUnauthorized {
		t.Errorf("build for a removed worker = %d %s; want 401", rec.Code, rec.Body)
	}
}

// setHost makes this test server a given Linux processor type, with siblingDir in dir, and puts both back afterwards.
func setHost(t *testing.T, arch, dir string) {
	t.Helper()
	prevOS, prevArch, prevDir := hostOS, hostArch, siblingDir
	hostOS, hostArch, siblingDir = "linux", arch, dir
	t.Cleanup(func() { hostOS, hostArch, siblingDir = prevOS, prevArch, prevDir })
}

// A worker on the other Linux processor type gets that build from the folder deploy/install.sh fills, with its sha256.
func TestTheBuildRouteServesTheOtherLinuxBuildWithItsChecksum(t *testing.T) {
	for _, c := range []struct{ host, other string }{{"amd64", "arm64"}, {"arm64", "amd64"}} {
		e, _, a, _, _, _, _ := stagedSetup(t)
		dir := t.TempDir()
		body := []byte("OTHER BUILD " + c.other)
		if err := os.WriteFile(filepath.Join(dir, "syp-linux-"+c.other), body, 0o755); err != nil {
			t.Fatal(err)
		}
		writeSiblingVersion(t, dir, c.other, e.srv.version)
		setHost(t, c.host, dir)
		rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=linux&arch="+c.other, "", workerAuth(a.Token), false)
		if rec.Code != http.StatusOK || rec.Body.String() != string(body) {
			t.Fatalf("host %s: build for linux/%s = %d %q; want the other build's bytes", c.host, c.other, rec.Code, rec.Body)
		}
		sum := sha256.Sum256(body)
		if got := rec.Header().Get("X-SYP-Sha256"); got != hex.EncodeToString(sum[:]) {
			t.Errorf("host %s: X-SYP-Sha256 = %q; want the other build's sha256", c.host, got)
		}
		if rec.Header().Get("X-SYP-Version") == "" {
			t.Errorf("host %s: X-SYP-Version is empty; want the server's version", c.host)
		}
	}
}

// Without the other build installed beside the server, its arch gets no_build, in the same sentence as any other platform.
func TestTheBuildRouteAnswersNoBuildWhenTheOtherLinuxBuildIsNotInstalled(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	setHost(t, "amd64", t.TempDir())
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=linux&arch=arm64", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusNotFound || !jsonHas(rec, `"no_build"`) || !jsonHas(rec, "This server has no build for linux/arm64.") {
		t.Fatalf("build for linux/arm64 with no sibling = %d %s; want 404 no_build", rec.Code, rec.Body)
	}
}

// writeSiblingVersion writes the .version file install.sh writes beside the other build.
func writeSiblingVersion(t *testing.T, dir, arch, version string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "syp-linux-"+arch+".version"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The other build is only for Linux: another OS on the other processor type still gets no_build.
func TestTheBuildRouteAnswersNoBuildForAnotherOSOfTheOtherArch(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "syp-linux-arm64"), []byte("OTHER"), 0o755); err != nil {
		t.Fatal(err)
	}
	setHost(t, "amd64", dir)
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=windows&arch=arm64", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusNotFound || !jsonHas(rec, `"no_build"`) {
		t.Fatalf("build for windows/arm64 = %d %s; want 404 no_build", rec.Code, rec.Body)
	}
}

// A sibling without its release version is not served: install.sh writes the version beside every build it installs.
func TestTheBuildRouteAnswersNoBuildForAnOtherLinuxBuildWithoutAVersion(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "syp-linux-arm64"), []byte("OTHER"), 0o755); err != nil {
		t.Fatal(err)
	}
	setHost(t, "amd64", dir)
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=linux&arch=arm64", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusNotFound || !jsonHas(rec, `"no_build"`) {
		t.Fatalf("build for linux/arm64 with no version file = %d %s; want 404 no_build", rec.Code, rec.Body)
	}
}

// A sibling one version behind this server is not served, even though its bytes are there (#1105 r2: it would be sent
// under the server's version header and the worker would loop).
func TestTheBuildRouteAnswersNoBuildForAnOtherLinuxBuildOfAnotherVersion(t *testing.T) {
	e, _, a, _, _, _, _ := stagedSetup(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "syp-linux-arm64"), []byte("OTHER"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSiblingVersion(t, dir, "arm64", e.srv.version+"-old")
	setHost(t, "amd64", dir)
	rec := e.do(http.MethodGet, "/api/worker/v2/binary?os=linux&arch=arm64", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusNotFound || !jsonHas(rec, `"no_build"`) {
		t.Fatalf("build for linux/arm64 of another version = %d %s; want 404 no_build", rec.Code, rec.Body)
	}
}
