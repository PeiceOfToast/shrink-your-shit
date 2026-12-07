// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// exeDigest is the sha256 of this server's own executable, kept until the file's size or time changes.
type exeDigest struct {
	mu   sync.Mutex
	path string
	size int64
	mod  time.Time
	sum  string
}

// sum returns the executable's sha256 and the file it was read from. It is computed once and recomputed when the
// file's size or modification time changes.
func (d *exeDigest) get(path string) (sum string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sum != "" && d.path == path && d.size == info.Size() && d.mod.Equal(info.ModTime()) {
		return d.sum, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	d.path, d.size, d.mod, d.sum = path, info.Size(), info.ModTime(), hex.EncodeToString(h.Sum(nil))
	return d.sum, nil
}

// workerBinary streams this server's own executable to a worker that asks for the os and arch it runs, with the
// sha256 and version of the build in headers. Another os or arch gets no_build. The version gate does not apply to
// this route: a worker the gate refuses is the one that needs this build. The token is still checked.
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
	if goos != runtime.GOOS || goarch != runtime.GOARCH {
		writeError(w, http.StatusNotFound, "no_build",
			fmt.Sprintf("This server has no build for %s/%s.", goos, goarch), "", 0)
		return
	}
	path, err := os.Executable()
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		internalError(w)
		return
	}
	sum, err := s.exe.get(path)
	if err != nil {
		internalError(w)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		internalError(w)
		return
	}
	defer f.Close()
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
