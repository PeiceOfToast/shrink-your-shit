// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The folder test on a paired machine (page 10): the page starts one, this machine writes a marker in
// its own view of the library's folder, the worker's next hello carries the test out, and its answer
// comes back on the wire. The worker's page reads the result from the detail and hears about it on
// the stream as worker.path_test.

// testWorkerPath is POST /workers/{id}/paths/test: one library's folder on a paired machine. An
// offline worker is refused before anything is started, and a library it does not take is refused
// with the page's own sentence. The worker is asked on its next hello.
func (s *Server) testWorkerPath(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	if offline, _, _ := s.workerPresence(ctx, rs, wk); offline {
		writeError(w, http.StatusConflict, "worker_offline",
			"This worker is offline, so its folder can't be checked.", "", 0)
		return
	}
	var in struct {
		LibraryID string `json:"libraryId"`
	}
	if !decode(w, r, &in) {
		return
	}
	libraryID, err := strconv.ParseInt(in.LibraryID, 10, 64)
	if err != nil || libraryID < 1 {
		writeError(w, http.StatusBadRequest, "invalid_setting", "Tick the library first.", "libraryId", 0)
		return
	}
	s.sweepPathTests(ctx, rs, wk.ID, true)
	// Asking again for a library that is already waiting replaces its probe: the file the old one
	// left goes rather than staying behind as a stranger in the folder.
	if pending, err := s.remoteStore(rs).PendingTests(ctx, wk.ID); err == nil {
		for _, p := range pending {
			if p.LibraryID == libraryID {
				removeProbeFiles(p)
			}
		}
	}
	probe, err := s.remoteStore(rs).StartTest(ctx, wk.ID, libraryID, rs.now())
	if err != nil {
		if errors.Is(err, remote.ErrNoMapping) {
			writeError(w, http.StatusBadRequest, "invalid_setting", "Tick the library first.", "libraryId", 0)
			return
		}
		internalError(w)
		return
	}
	// A library with no folder set on this worker has nothing to look in. Testing it as "" would look in the working
	// directory, so the test ends here with a sentence the page shows, and no worker log line: nothing went wrong on the
	// worker.
	if strings.TrimSpace(probe.WorkerPath) == "" {
		if _, err := s.remoteStore(rs).EndTest(ctx, wk.ID, probe.ID, remote.TestUntested, remote.NoFolderMessage, rs.now()); err != nil {
			internalError(w)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			State string `json:"state"`
		}{remote.TestUntested})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		State string `json:"state"`
	}{remote.TestPending})
}

// sweepPathTests ends the worker's tests nobody answered inside remote.PathTestTimeout, removes their
// probe files, and tells the page. The worker page, the worker's hello and the next test all run it,
// so a test never waits forever and a restarted server ends the ones it inherited the same way.
func (s *Server) sweepPathTests(ctx context.Context, rs *Deps, workerID string, online bool) {
	now := rs.now()
	waited := strconv.Itoa(int(remote.PathTestTimeout.Seconds())) + " s"
	message := "The worker didn't answer within " + waited + "."
	if !online {
		message = "The worker didn't answer within " + waited + "; it is offline."
	}
	before := now.Add(-remote.PathTestTimeout)
	// The markers go before the tests are ended: ending them is what the page and a test can see.
	due, err := s.remoteStore(rs).ExpiringTests(ctx, workerID, before)
	if err != nil {
		return
	}
	for _, p := range due {
		removeProbeFiles(p)
	}
	ended, err := s.remoteStore(rs).ExpireTests(ctx, workerID, before, now, message)
	if err != nil {
		return
	}
	for _, p := range ended {
		s.pathTestEvent(rs, workerID, p.LibraryID, message)
	}
}

// pathTestEvent tells the page a folder test ended. The message is empty for a pass; a failure
// carries the sentence the page shows.
func (s *Server) pathTestEvent(rs *Deps, workerID string, libraryID int64, message string) {
	if rs.Events == nil {
		return
	}
	level := events.LevelInfo
	if message != "" {
		level = events.LevelWarn
		// The log names the worker by its name, so a line from the server says which machine answered.
		if wk, err := s.workerStore(rs).Get(context.Background(), workerID); err == nil && wk.Name != "" {
			message = strings.Replace(message, "This worker ", wk.Name+" ", 1)
		}
	}
	_ = rs.Events.Emit(events.Event{
		Level: level, Kind: events.KindWorkerPathTest, Code: string(events.KindWorkerPathTest),
		Source: "workers", WorkerID: workerID, LibraryID: strconv.FormatInt(libraryID, 10), Message: message,
	})
}

// removeProbeFiles removes both markers a test may have left: this machine's in its own view of the
// folder, and the worker's in its view (which is the same folder when the mapping is right). A file
// that is already gone, or in a folder that went away, is fine.
func removeProbeFiles(p remote.Probe) {
	for _, name := range []string{remote.ProbeName(p.ID), remote.ProbeWriteName(p.ID)} {
		_ = os.Remove(filepath.Join(p.ServerPath, name))
	}
}

// dropReplacedProbes removes the markers of tests a save ended. The store keeps a waiting test only
// when the folder and mode did not change, so any other waiting test's file would otherwise stay in
// a folder nobody tests again.
func dropReplacedProbes(waiting []remote.Probe, wanted []remote.WantedLibrary) {
	for _, p := range waiting {
		kept := false
		for _, w := range wanted {
			if w.LibraryID == p.LibraryID && w.WorkerPath == p.WorkerPath &&
				(w.Mode == remote.ModeReadWrite) == p.Write {
				kept = true
				break
			}
		}
		if !kept {
			removeProbeFiles(p)
		}
	}
}
