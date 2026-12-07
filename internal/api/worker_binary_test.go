// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"runtime"
	"testing"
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
