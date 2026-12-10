// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// exeDigest is the sha256 of this server's own build, kept until the file's size or time changes.
type exeDigest struct {
	mu   sync.Mutex
	size int64
	mod  time.Time
	sum  string
}

// get is the sha256 of the open executable f. It is read once and kept until the file's size or time changes, and f is
// left at its start, ready to be served.
func (d *exeDigest) get(f *os.File) (sum string, err error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sum != "" && d.size == info.Size() && d.mod.Equal(info.ModTime()) {
		return d.sum, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	d.size, d.mod, d.sum = info.Size(), info.ModTime(), hex.EncodeToString(h.Sum(nil))
	return d.sum, nil
}

// runningBuild opens the executable this process runs. On Linux that is /proc/self/exe: the file the process was
// started from, which stays the same when a new build is put at its path without a restart. Serving the path instead
// would send the new file under the old version, and a worker would fetch it, see the same version and ask again.
// Elsewhere it is the executable's path. A test replaces it.
var runningBuild = func() (*os.File, error) {
	if runtime.GOOS == "linux" {
		if f, err := os.Open("/proc/self/exe"); err == nil {
			return f, nil
		}
	}
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

// hostOS and hostArch are the platform this server runs on. Tests set them to exercise the other platforms.
var hostOS, hostArch = runtime.GOOS, runtime.GOARCH

// siblingDir holds the build for the other Linux processor type, installed beside this server by deploy/install.sh
// from the same release (#1091 gap: an arm64 worker on an amd64 server could never self-update).
var siblingDir = "/usr/local/lib/syp"

// siblingBuild is the file for a worker on the other Linux processor type: amd64 for an arm64 server and the reverse.
// Any other os or arch has none.
func siblingBuild(goos, goarch string) (string, bool) {
	if hostOS != "linux" || goos != "linux" || goarch == hostArch || (goarch != "amd64" && goarch != "arm64") {
		return "", false
	}
	return filepath.Join(siblingDir, "syp-linux-"+goarch), true
}

// siblingCurrent reports whether the sibling build at path is this server's release: install.sh writes the release
// version beside it (path + ".version"), and the file must hold this server's version exactly. A missing file, an error
// reading it, or another version is not served, so a sibling left behind by an earlier release never reaches a worker
// (#1105 r2).
func siblingCurrent(path, version string) bool {
	raw, err := os.ReadFile(path + ".version")
	return err == nil && strings.TrimSpace(string(raw)) == version
}

// workerBinary streams a build to a worker that asks for the os and arch it runs, with the sha256 and version of the
// build in headers: this server's own executable for its own os and arch, the other Linux processor type's build
// from siblingDir for that one. Anything else, or a sibling that is not installed, gets no_build. The version gate does
// not apply to this route: a worker the gate refuses is the one that needs this build. The token is still checked.
func (s *Server) workerBinary(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	if _, err := s.remoteStore(rs).Hello(r.Context(), token, workerProtocol(r)); err != nil {
		if writeWorkerRefusal(w, err) {
			return
		}
		internalError(w)
		return
	}
	goos, goarch := r.URL.Query().Get("os"), r.URL.Query().Get("arch")
	noBuild := func() {
		writeError(w, http.StatusNotFound, "no_build",
			fmt.Sprintf("This server has no build for %s/%s.", goos, goarch), "", 0)
	}
	if goos == hostOS && goarch == hostArch {
		f, err := runningBuild()
		if err != nil {
			internalError(w)
			return
		}
		defer f.Close()
		s.serveBuild(w, f, &s.exe)
		return
	}
	path, ok := siblingBuild(goos, goarch)
	if !ok || !siblingCurrent(path, s.version) {
		noBuild()
		return
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		noBuild() // the other processor type's build was not installed beside this server
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	defer f.Close()
	s.serveBuild(w, f, &s.sibling)
}

// serveBuild writes the open build f with its sha256 (kept in digest) and this server's version.
func (s *Server) serveBuild(w http.ResponseWriter, f *os.File, digest *exeDigest) {
	sum, err := digest.get(f)
	if err != nil {
		internalError(w)
		return
	}
	info, err := f.Stat()
	if err != nil {
		internalError(w)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	w.Header().Set("X-SYP-Version", s.version)
	w.Header().Set("X-SYP-Sha256", sum)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// updateStates are the states a worker may report about its own update. The worker's words are checked here, so a
// state the server does not know is not kept.
var updateStates = map[string]bool{"waiting": true, "updating": true, "failed": true}

// setUpdate keeps what a worker's hello says about its self-update, and reports whether what the page shows changed.
// A hello with none clears it: a worker on the server's build sends no update. The worker's words are bounded: an
// unknown state is dropped (so it clears too), `to` is clipped to 64 characters and `error` to 300, and `at` is when
// this server received the change, not the worker's clock. A repeat of the same state keeps its time and changes
// nothing.
func (s *Server) setUpdate(workerID string, u *remote.UpdateState, now time.Time) bool {
	s.updatesMu.Lock()
	defer s.updatesMu.Unlock()
	prev, had := s.updates[workerID]
	if u == nil || !updateStates[u.State] {
		if !had {
			return false
		}
		delete(s.updates, workerID)
		return true
	}
	next := workerUpdateJSON{State: u.State, To: clipText(u.To, 64), At: now.UTC().Format(time.RFC3339)}
	if u.Error != nil {
		msg := clipText(*u.Error, 300)
		next.Error = &msg
	}
	if had && prev.State == next.State && prev.To == next.To && sameText(prev.Error, next.Error) {
		return false
	}
	if s.updates == nil {
		s.updates = map[string]workerUpdateJSON{}
	}
	s.updates[workerID] = next
	return true
}

// sameText says whether two optional texts are the same: both absent, or both present and equal.
func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// updateOf is the self-update state a worker row shows, or nil when there is none.
func (s *Server) updateOf(workerID string) *workerUpdateJSON {
	s.updatesMu.Lock()
	defer s.updatesMu.Unlock()
	if v, ok := s.updates[workerID]; ok {
		return &v
	}
	return nil
}
