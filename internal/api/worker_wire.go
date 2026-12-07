// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The worker wire (/api/worker/v2/*): what the other machine itself calls. It has its own tokens,
// checked here and nowhere else, and one transport rule — plain HTTP only from this network. It
// never sees the browser's session or the access token, and the browser's token never works here.

// joinBodyJSON is what a machine sends when it asks to join: what it calls itself, what it runs on, the encoder
// families it appears to have, and the random id it keeps.
type joinBodyJSON struct {
	Name      string   `json:"name"`
	OS        string   `json:"os"`
	Arch      string   `json:"arch"`
	Version   string   `json:"version"`
	Encoders  []string `json:"encoders"`
	MachineID string   `json:"machineId"`
}

type joinWireJSON struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	ExpiresAt string `json:"expiresAt"`
}

type joinStateWireJSON struct {
	State    string `json:"state"`
	WorkerID string `json:"workerId,omitempty"`
	Name     string `json:"name,omitempty"`
	Token    string `json:"token,omitempty"`
	API      int    `json:"api,omitempty"`
}

type helloWireJSON struct {
	WorkerID            string             `json:"workerId"`
	Name                string             `json:"name"`
	HeartbeatSeconds    int                `json:"heartbeatSeconds"`
	OfflineAfterSeconds int                `json:"offlineAfterSeconds"`
	PathTests           []pathTestWireJSON `json:"pathTests,omitempty"`
	// FamilySlots is the places per card family this worker has, as the Workers page shows them: the worker gives each
	// card family that many jobs at once. Absent means one place per card family (the worker's own default).
	FamilySlots map[string]int `json:"familySlots,omitempty"`
	// Test asks the machine to run the encoder test the page started; only a build whose hello said it can test
	// is ever asked.
	Test *remote.TestAsk `json:"test,omitempty"`
	// ServerVersion is this server's version. A worker whose own version differs updates to it (worker wire only).
	ServerVersion string `json:"serverVersion,omitempty"`
}

// pathTestWireJSON is one folder test the worker is asked to check: where the folder is on that
// machine, where it is on this one (for a failure's sentence), and whether read_write means the
// worker must leave a file of its own too. This machine's marker is at
// <path>/.syp-pathtest-<id> on the worker's side.
type pathTestWireJSON struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	ServerPath string `json:"serverPath"`
	Write      bool   `json:"write"`
}

// pathTestReportJSON is the worker's answer to a folder test: whether it saw this machine's marker
// in the folder, and its own sentence when it didn't.
type pathTestReportJSON struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// workerJoin is POST /api/worker/v2/join: a machine asks to join, with no code. The request waits for the person's
// Allow or Deny; a machine denied before is refused at once, and an address that asks too often is refused for a
// while.
func (s *Server) workerJoin(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	if !s.workerVersion(w, r, false) {
		return
	}
	var in joinBodyJSON
	if !decode(w, r, &in) {
		return
	}
	j, err := s.remoteStore(rs).Join(r.Context(), remote.JoinAsk{
		Name: in.Name, Address: remoteHost(r), Protocol: workerProtocol(r), MachineID: in.MachineID,
		OS: cleanSystemText(in.OS), Arch: cleanSystemText(in.Arch),
		Version: cleanSystemText(in.Version), Encoders: cleanJoinEncoders(in.Encoders),
	})
	switch {
	case errors.Is(err, remote.ErrJoinDenied):
		writeError(w, http.StatusForbidden, "join_denied", "This computer was not allowed to join.", "", 0)
	case errors.Is(err, remote.ErrTooManyTries):
		writeError(w, http.StatusTooManyRequests, "too_many_tries",
			"Too many join requests from this machine. Wait a while, then try again.", "",
			int(remote.JoinRateWindow.Seconds()))
	case errors.Is(err, remote.ErrMachineWaiting):
		writeError(w, http.StatusConflict, "join_waiting", "A request from this machine is already waiting.", "", 0)
	case errors.Is(err, remote.ErrTooManyWaiting):
		writeError(w, http.StatusServiceUnavailable, "too_many_join_requests",
			"Too many machines are waiting to join. Answer one, then try again.", "", 0)
	case errors.Is(err, remote.ErrBadName):
		writeError(w, http.StatusBadRequest, "invalid_request",
			"Enter a name for this computer, up to 64 characters.", "name", 0)
	case errors.Is(err, remote.ErrBadMachine):
		writeError(w, http.StatusBadRequest, "invalid_request",
			"This machine's id is missing or too long.", "machineId", 0)
	case err != nil:
		internalError(w)
	default:
		// A join request arrived: every open page refetches the list (live-events-api.md v4).
		s.changed(rs, events.KindPairingChanged, j.ID)
		writeJSON(w, http.StatusOK, joinWireJSON{
			ID: j.ID, Secret: j.Secret, ExpiresAt: j.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
}

// workerJoinState is the joining machine's poll: pending, allowed with its token, or a refusal. An
// unknown request and a wrong secret answer the same, so neither says which requests exist.
func (s *Server) workerJoinState(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if !workerTransport(w, r) {
		return
	}
	if !s.workerVersion(w, r, false) {
		return
	}
	answer, err := s.remoteStore(rs).Poll(r.Context(), r.PathValue("id"), r.Header.Get("X-SYP-Join"))
	switch {
	case errors.Is(err, remote.ErrJoinNotFound):
		writeError(w, http.StatusNotFound, "join_not_found", "This join request isn't here any more.", "", 0)
	case errors.Is(err, remote.ErrJoinExpired):
		writeError(w, http.StatusGone, "join_expired", "This join request ran out of time. Join again to send a new request.", "", 0)
	case errors.Is(err, remote.ErrJoinDenied):
		writeError(w, http.StatusForbidden, "join_denied", "This computer was not allowed to join.", "", 0)
	case err != nil:
		internalError(w)
	default:
		writeJSON(w, http.StatusOK, joinStateWireJSON{
			State: answer.State, WorkerID: answer.WorkerID, Name: answer.Name,
			Token: answer.Token, API: remote.Protocol,
		})
	}
}

// helloBodyJSON is the heartbeat's optional body: why this machine takes no work now (or none when it does), and the
// encoder families its detector found.
type helloBodyJSON struct {
	HoldingBack *workerHoldingBackJSON `json:"holdingBack"`
	Encoders    []hw.FamilyReport      `json:"encoders,omitempty"`
	// CanTest says this build understands a hello answer's test ask. Every hello carries it, so a machine that goes
	// back to an older build stops being asked.
	CanTest bool `json:"canTest,omitempty"`
	// Update is the worker's self-update state. Absent when it has nothing to report, which clears what was kept.
	Update *remote.UpdateState `json:"update,omitempty"`
}

// workerHello is the heartbeat: the token names the worker, and the time and protocol are kept. Its optional body
// says why the machine takes no work now; every hello sets it, so a later one with none clears it.
func (s *Server) workerHello(w http.ResponseWriter, r *http.Request) {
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
	if writeWorkerRefusal(w, err) {
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	// The heartbeat carries two things: why this machine takes no work now (every hello sets it, so a later one with
	// none clears it), and what its detector found, so the worker page lists its encoder families as it lists this
	// computer's (the encoders API doc). A worker that sends no body keeps the report the server has.
	var in helloBodyJSON
	if !decodeOptional(w, r, &in) {
		return
	}
	s.setHolding(wk.ID, in.HoldingBack)
	s.setCanTest(wk.ID, in.CanTest)
	if s.setUpdate(wk.ID, in.Update, rs.now()) {
		s.changed(rs, events.KindWorkerChanged, wk.ID)
	}
	if in.Encoders != nil {
		if err := s.workerStore(rs).SetReport(r.Context(), wk.ID, cleanReports(in.Encoders)); err != nil {
			internalError(w)
			return
		}
	}
	// A hello is also where the worker hears about folder tests: this machine writes its marker in the
	// folder, and the worker looks for it there. A marker this machine cannot write ends the test at
	// once, in this machine's own words, rather than asking the worker to look for nothing.
	s.sweepPathTests(r.Context(), rs, wk.ID, true)
	pending, err := s.remoteStore(rs).PendingTests(r.Context(), wk.ID)
	if err != nil {
		internalError(w)
		return
	}
	answer := helloWireJSON{
		WorkerID: wk.ID, Name: wk.Name,
		HeartbeatSeconds:    int(remote.HeartbeatEvery.Seconds()),
		OfflineAfterSeconds: int(remote.OfflineAfter.Seconds()),
		ServerVersion:       s.version,
	}
	// The places come from the same resolved setting the Workers page reads, after this hello's report is stored.
	stored, err := s.workerStore(rs).Get(r.Context(), wk.ID)
	if err != nil {
		internalError(w)
		return
	}
	answer.FamilySlots = familySlotsWire(s.workerFamilies(rs, stored))
	if runID, ok := s.runningRemoteTest(wk.ID); ok {
		answer.Test = &remote.TestAsk{RunID: runID}
	}
	for _, p := range pending {
		if err := os.WriteFile(filepath.Join(p.ServerPath, remote.ProbeName(p.ID)), []byte(remote.ProbeContent), 0o644); err != nil {
			message := "This computer can't write " + p.ServerPath + "."
			if ended, err := s.remoteStore(rs).EndTest(r.Context(), wk.ID, p.ID, remote.TestFailed, message, rs.now()); err == nil && ended {
				s.pathTestEvent(rs, wk.ID, p.LibraryID, message)
			}
			continue
		}
		answer.PathTests = append(answer.PathTests, pathTestWireJSON{
			ID: p.ID, Path: p.WorkerPath, ServerPath: p.ServerPath, Write: p.Write,
		})
	}
	writeJSON(w, http.StatusOK, answer)
}

// What a paired machine's report may add to the page: the families this build knows, with a status the page
// understands, and text and codec lists short enough for a page to read. The numbers are generous for a real report
// and only bite a malformed or hostile one.
const (
	reportTextLimit  = 200 // characters of a label, a device name or a reason
	reportCodecsMax  = 32  // codecs listed for one family (a card has a handful)
	reportCodecLimit = 64  // characters of one codec's encoder name
)

// cleanReports keeps what the server can show: the families this build knows, with a status the page understands.
// The report is a paired machine's own words on the wire, so anything else is dropped rather than listed, and long
// text is cut between characters rather than shown unbounded.
func cleanReports(in []hw.FamilyReport) []hw.FamilyReport {
	out := make([]hw.FamilyReport, 0, len(in))
	for _, r := range in {
		switch r.Family {
		case string(encode.FamilyNVENC), string(encode.FamilyQSV), string(encode.FamilyVAAPI),
			string(encode.FamilyAMF), string(encode.FamilyCPU):
		default:
			continue
		}
		switch r.Status {
		case hw.FamilyOK, hw.FamilyFailing, hw.FamilyUntested:
		default:
			r.Status = hw.FamilyUntested
		}
		r.Label = clipText(r.Label, reportTextLimit)
		r.Device = clipText(r.Device, reportTextLimit)
		r.Reason = clipText(r.Reason, reportTextLimit)
		if len(r.Codecs) > reportCodecsMax {
			r.Codecs = r.Codecs[:reportCodecsMax]
		}
		for i := range r.Codecs {
			r.Codecs[i].Name = clipText(r.Codecs[i].Name, reportCodecLimit)
		}
		out = append(out, r)
	}
	return out
}

// clipText keeps s to n characters, cutting between them rather than inside one.
func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// workerPathTest is the worker's answer to a folder test. For read_write this machine also checks for
// the file the worker left beside its marker, in this machine's own view: only a mapping that points
// at the same folder has both. The first answer ends the test; a test that already ended is ignored,
// and the probe files go in either case. A removed worker's token is refused as on every wire call.
func (s *Server) workerPathTest(w http.ResponseWriter, r *http.Request) {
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
	if writeWorkerRefusal(w, err) {
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if !s.workerVersion(w, r, true) {
		return
	}
	var in pathTestReportJSON
	if !decode(w, r, &in) {
		return
	}
	p, found, err := s.remoteStore(rs).ProbeByID(r.Context(), wk.ID, in.ID)
	if err != nil {
		internalError(w)
		return
	}
	if found {
		state, message := remote.TestOK, ""
		switch {
		case !in.OK:
			state, message = remote.TestFailed, workerSentence(in.Message)
		case p.Write:
			if _, err := os.Stat(filepath.Join(p.ServerPath, remote.ProbeWriteName(p.ID))); err != nil {
				state = remote.TestFailed
				message = "The worker's test file didn't appear in " + p.ServerPath + ". The mapping doesn't point to the same folder."
			}
		}
		// The markers go before the test is ended: ending it is what the page (and the test) can see, so a folder
		// that reads as ended must already be clean. The worker's own marker was checked above, before this removal.
		removeProbeFiles(p)
		if ended, err := s.remoteStore(rs).EndTest(r.Context(), wk.ID, p.ID, state, message, rs.now()); err == nil && ended {
			s.pathTestEvent(rs, wk.ID, p.LibraryID, message)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

// workerText is the worker's own words, ready for the page: control characters gone, whitespace
// trimmed, and a length a person can read.
func workerText(s string) string {
	s = strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

// workerSentence is the worker's own failure sentence. A machine that says nothing gets a sentence
// that still explains what it was asked.
func workerSentence(s string) string {
	if s = workerText(s); s == "" {
		return "The worker couldn't check the folder."
	}
	return s
}

// writeWorkerToken is the one sentence a removed worker's token gets: pair it again.
func writeWorkerToken(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "worker_token",
		"This worker was removed, or its token is no longer valid. Pair it again.", "", 0)
}

// writeWorkerRefusal answers a worker call whose token the store refused: a worker the server removed is told so, and an
// unknown token keeps the old answer. It reports whether it answered.
func writeWorkerRefusal(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, remote.ErrWorkerRemoved):
		writeError(w, http.StatusUnauthorized, "worker_removed", "This worker was removed by the server.", "", 0)
	case errors.Is(err, remote.ErrBadToken):
		writeWorkerToken(w)
	default:
		return false
	}
	return true
}

// workerTransport refuses plain HTTP from outside this network, and plain HTTP through a proxy. A
// forwarding header means the client this server sees is the proxy: from anywhere in the world a
// same-host proxy makes every client look like loopback, so the real client is unknown. A worker
// never needs one: the pairing command carries this machine's own LAN address. TLS may come from
// anywhere: it is a proxy's termination, not this server's listener (L-REM-2, backend-plan §8).
func workerTransport(w http.ResponseWriter, r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !forwarded(r) && remote.InLAN(remoteHost(r)) {
		return true
	}
	writeError(w, http.StatusForbidden, "https_required",
		"This computer only takes workers from its own network over plain HTTP. Use an HTTPS address from anywhere else.", "", 0)
	return false
}

// workerVersion is the wire's version gate (L-REM-2): the worker must speak this server's api level. One built
// against another level is told to update and stops for good on that answer, rather than its calls being half
// understood. It answers 426 update_worker, as the wire's first gate does for a plain-HTTP refusal. Only a call
// whose token this server has already checked is told the version (named): join and join-state have no token yet,
// so they answer without it, and a stranger learns only that it must update.
func (s *Server) workerVersion(w http.ResponseWriter, r *http.Request, named bool) bool {
	if remote.APILevel(r.Header.Get("X-SYP-Worker")) == remote.Protocol {
		return true
	}
	message := "Update this worker to the server's version."
	if named {
		message = "Update this worker to " + s.version + "."
	}
	writeError(w, http.StatusUpgradeRequired, "update_worker", message, "", 0)
	return false
}

// forwarded says the request came through a proxy, which every proxy names one way or another.
func forwarded(r *http.Request) bool {
	for _, name := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Forwarded-Proto"} {
		if len(r.Header.Values(name)) != 0 {
			return true
		}
	}
	return false
}

// workerProtocol is the worker's X-SYP-Worker line, kept with the worker: "<version>; api=<n>", with
// control characters dropped and capped.
func workerProtocol(r *http.Request) string {
	v := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return -1
		}
		return c
	}, r.Header.Get("X-SYP-Worker"))
	v = strings.TrimSpace(v)
	if len(v) > 64 {
		v = v[:64]
	}
	return v
}

// familySlotsWire is each family's places by name, the shape the hello answer carries (nil when the worker has none).
func familySlotsWire(fams []workers.Family) map[string]int {
	if len(fams) == 0 {
		return nil
	}
	out := make(map[string]int, len(fams))
	for _, f := range fams {
		out[f.Family] = f.Slots
	}
	return out
}

// joinTextLimit is the most characters a join keeps of its os, arch and version, as a hello's reports are clipped.
const joinTextLimit = 64

// joinEncodersMax is how many encoder families a join keeps.
const joinEncodersMax = 8

// cleanJoinEncoders keeps the families this build knows, at most joinEncodersMax of them: a join's list is shown on the
// page, so anything else is dropped rather than recorded.
func cleanJoinEncoders(in []string) []string {
	out := []string{}
	for _, name := range in {
		if _, ok := knownFamily(name); !ok {
			continue
		}
		if len(out) == joinEncodersMax {
			break
		}
		out = append(out, name)
	}
	return out
}

// cleanSystemText is a join's os, arch or version as the page may show it: control characters dropped, then clipped.
func cleanSystemText(s string) string {
	kept := make([]rune, 0, len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		kept = append(kept, r)
	}
	return clipText(string(kept), joinTextLimit)
}
