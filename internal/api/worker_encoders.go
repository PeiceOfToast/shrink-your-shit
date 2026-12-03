// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The paired machine's encoder test (page 10's Test the encoders): the server asks in a hello's answer, the machine
// runs the pass and posts each verdict back, and the last post ends the run. The wire additions are optional, so a
// machine built before this keeps taking jobs; its hello does not say it can test, and the page is refused instead.

// remoteTest is where a run the person asked for on a paired machine stands. It lives in memory: a server restart
// has no run to wait for, and the page reads the worker again to find that out.
type remoteTest struct {
	RunID      string
	Running    bool
	FinishedAt time.Time
}

// startRemoteTest begins a run for a paired machine and returns its id, or the id of the run already going: two
// clicks do not test twice. The id carries the time it was minted, so a machine never takes a run offered after a
// server restart for the one it already ran, and the number behind it keeps two runs in one millisecond apart.
func (s *Server) startRemoteTest(workerID string, now time.Time) string {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	if st, ok := s.tests[workerID]; ok && st.Running {
		return st.RunID
	}
	s.testSeq++
	id := strconv.FormatInt(now.UnixMilli(), 36) + "-" + strconv.Itoa(s.testSeq)
	if s.tests == nil {
		s.tests = map[string]*remoteTest{}
	}
	s.tests[workerID] = &remoteTest{RunID: id, Running: true}
	return id
}

// remoteTestState is where a paired machine's latest run stands, for its row. ok is false before any run.
func (s *Server) remoteTestState(workerID string) (*workerTestStateJSON, bool) {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	st, ok := s.tests[workerID]
	if !ok {
		return nil, false
	}
	out := &workerTestStateJSON{RunID: st.RunID, Running: st.Running}
	if !st.FinishedAt.IsZero() {
		at := st.FinishedAt.UTC().Format(time.RFC3339)
		out.FinishedAt = &at
	}
	return out, true
}

// runningRemoteTest is the run a hello's answer should offer this machine, if one is going.
func (s *Server) runningRemoteTest(workerID string) (string, bool) {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	st, ok := s.tests[workerID]
	if !ok || !st.Running {
		return "", false
	}
	return st.RunID, true
}

// remoteTestWaiting says whether this is the run the server is still waiting for: a late or repeated post for a run
// that ended changes nothing.
func (s *Server) remoteTestWaiting(workerID, runID string) bool {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	st, ok := s.tests[workerID]
	return ok && st.Running && st.RunID == runID
}

// endRemoteTest finishes a run that is going: its pass said it was done, or its machine went away. A post for a run
// that is not this one, or no longer running, is left alone.
func (s *Server) endRemoteTest(workerID, runID string, at time.Time) bool {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	st, ok := s.tests[workerID]
	if !ok || !st.Running || (runID != "" && st.RunID != runID) {
		return false
	}
	st.Running, st.FinishedAt = false, at
	return true
}

// setCanTest keeps what a machine's last hello said about on-demand tests: a build that knows the test ask says so
// on every hello, so a machine that goes back to an older build is offered none.
func (s *Server) setCanTest(workerID string, can bool) {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	if !can {
		delete(s.canTest, workerID)
		return
	}
	if s.canTest == nil {
		s.canTest = map[string]bool{}
	}
	s.canTest[workerID] = true
}

// canTestOf is whether a machine's last hello said its build understands the test ask.
func (s *Server) canTestOf(workerID string) bool {
	s.testMu.Lock()
	defer s.testMu.Unlock()
	return s.canTest[workerID]
}

// workerProbe takes one encoder test result from a paired machine: a verdict, or the pass's end with the families
// it found. Only the run the server is waiting for is taken.
func (s *Server) workerProbe(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return
	}
	wk, err := s.remoteStore(rs).Hello(r.Context(), token, workerProtocol(r))
	if errors.Is(err, remote.ErrBadToken) {
		writeWorkerToken(w)
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	var in remote.ProbeCall
	if !decode(w, r, &in) {
		return
	}
	if in.Done {
		if err := s.remoteTestDone(r.Context(), rs, wk.ID, in); err != nil {
			internalError(w)
			return
		}
	} else {
		s.remoteTestVerdict(r.Context(), rs, wk.ID, in)
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// remoteTestDone ends the run and keeps the report the finished pass found. The families are said on the app's
// stream when they changed, so an open Workers page re-reads the worker (the encoders API doc).
func (s *Server) remoteTestDone(ctx context.Context, rs *Deps, workerID string, in remote.ProbeCall) error {
	if !s.remoteTestWaiting(workerID, in.RunID) {
		return nil
	}
	changed := false
	if in.Encoders != nil {
		next := cleanReports(in.Encoders)
		old, err := s.workerStore(rs).Get(ctx, workerID)
		if err != nil {
			return err
		}
		changed = !reflect.DeepEqual(old.Report, next)
		if err := s.workerStore(rs).SetReport(ctx, workerID, next); err != nil {
			return err
		}
	}
	s.endRemoteTest(workerID, in.RunID, rs.now())
	if changed && rs.Events != nil {
		_ = rs.Events.Emit(events.Event{
			Kind: events.KindWorkerEncoders, Level: events.LevelInfo, Source: "hw", Code: "encoders.changed",
			WorkerID: workerID, Message: "The encoders this worker found changed.",
			Data: map[string]any{"workerId": workerID},
		})
	}
	return nil
}

// remoteTestVerdict re-emits one verdict as this worker's probe event, in the words this computer's own test uses,
// and records a working encoder into its pauses: a test the person ran is the strongest answer there is.
func (s *Server) remoteTestVerdict(ctx context.Context, rs *Deps, workerID string, in remote.ProbeCall) {
	if !s.remoteTestWaiting(workerID, in.RunID) {
		return
	}
	encoder := workerText(in.Encoder)
	if encoder == "" {
		return
	}
	message := encoder + ": passed its test"
	data := map[string]any{"runId": in.RunID, "encoder": encoder, "available": in.Available}
	if !in.Available {
		reason := workerText(in.Reason)
		message = encoder + ": failed its test: " + reason
		data["reason"] = reason
	}
	if rs.Events != nil {
		_ = rs.Events.Emit(events.Event{Kind: events.KindProbe, Level: events.LevelInfo, Source: "hw",
			Code: "encoder.probe", WorkerID: workerID, Message: message, Data: data})
	}
	fam, known := knownFamily(in.Family)
	if !in.Available || !known {
		return
	}
	pauses := hw.NewPauses(rs.DB, rs.now, rs.Events)
	if _, err := pauses.Record(ctx, workerID, fam, true); err != nil && rs.Events != nil {
		_ = rs.Events.Emit(events.Event{Kind: events.KindWarning, Level: events.LevelWarn, Source: "hw",
			Code: "encoder.state", WorkerID: workerID,
			Message: "The encoder test's result could not be saved: " + err.Error()})
	}
}

// knownFamily is a report's family as this build knows it: anything else is dropped rather than recorded.
func knownFamily(name string) (encode.Family, bool) {
	f := encode.Family(name)
	switch f {
	case encode.FamilyNVENC, encode.FamilyQSV, encode.FamilyVAAPI, encode.FamilyAMF, encode.FamilyCPU:
		return f, true
	}
	return "", false
}
