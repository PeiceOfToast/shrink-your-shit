// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	encode "github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/pathmap"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/workers"
)

// The Workers page (page 10): the list, and the built-in worker's settings. Stage 3 has one worker,
// "local"; the store holds its settings, the queue says what it is doing, and the hardware detector
// says which card it has.

// workerUpdateJSON is a worker's self-update state, as types.ts shapes WorkerUpdate.
type workerUpdateJSON struct {
	State string  `json:"state"`
	To    string  `json:"to"`
	Error *string `json:"error"`
	At    string  `json:"at"`
}

// workerJSON is one row of the Workers table, as types.ts shapes Worker. The live parts (state, now,
// doneToday) come from the queue; the settings from the workers store.
type workerJSON struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Hostname string              `json:"hostname"`
	Address  string              `json:"address"`
	Local    bool                `json:"local"`
	State    string              `json:"state"`
	Since    *string             `json:"since"`
	Slots    int                 `json:"slots"`
	GPU      *workerGPU          `json:"gpu"`
	Encoders []workerEncoderJSON `json:"encoders"`
	// Now is every file the worker is running, in the order they began; [] when it is running none (idle or offline).
	Now            []workerNow            `json:"now"`
	DoneToday      int                    `json:"doneToday"`
	Paused         bool                   `json:"paused"`
	PausedGlobally bool                   `json:"pausedGlobally"`
	Finishing      int                    `json:"finishing"`
	Test           *workerTestStateJSON   `json:"test"`
	HoldingBack    *workerHoldingBackJSON `json:"holdingBack"`
	// Version is the build the worker last reported, by hello or at join (this computer's is the server's);
	// null when it has reported none. ServerVersion is this server's build. OlderBuild is true when a worker's build differs
	// from the server's: build strings don't order, so "older" means "not this build".
	Version       *string `json:"version"`
	ServerVersion string  `json:"serverVersion"`
	OlderBuild    bool    `json:"olderBuild"`
	// LastSeen is when the server last heard the worker's hello; null before the first one. This computer is the
	// server itself, so it is always now.
	LastSeen *string `json:"lastSeen"`
	// Speed is the worker's measured speed, the median of its last finished runs (x realtime); null before any run.
	// BusyUntil is when it next has a free place; null when it has one now, or the wait is not known.
	Speed     *float64 `json:"speed"`
	BusyUntil *string  `json:"busyUntil"`
	// Update says a waiting, updating or failed self-update. Nothing sets it yet: the self-update PR does. It is null.
	Update *workerUpdateJSON `json:"update"`
}

// The codes a worker row's holdingBack carries (page 10). low_disk is the machine's own, from its hello; no_libraries
// and no_usable_libraries are the server's, for a paired machine that has no library on its list yet and one with
// none that has passed its folder test, and a hello's own reason wins over either.
const (
	holdingLowDisk           = "low_disk"
	holdingNoLibraries       = "no_libraries"
	holdingNoUsableLibraries = "no_usable_libraries"
)

// noLibrariesMessage is what the row says for a paired machine with no library: nothing on its list means no work it
// may take. noUsableLibrariesMessage is the same for a machine whose libraries are all unusable, which the claim path
// skips the way it skips a missing one. Page 10 shows either as the reason the machine is holding back.
const (
	noLibrariesMessage       = "Not taking work: no libraries yet."
	noUsableLibrariesMessage = "Not taking work: no library has passed its folder test."
)

// workerHoldingBackJSON is why a paired machine takes no work now (page 10): a known code and the machine's own
// sentence, from its last hello. nil for this computer, for one that is offline, and for one that takes work.
type workerHoldingBackJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// workerTestStateJSON is where the latest encoder test the person asked for stands (page 10): its id, whether it is
// still going, and when it finished. nil before any run.
type workerTestStateJSON struct {
	RunID      string  `json:"runId"`
	Running    bool    `json:"running"`
	FinishedAt *string `json:"finishedAt"`
}

// workerGPU is the card's friendly name and the family its HEVC encoder belongs to (page 10's
// gpu.family: qsv, nvenc, vaapi or amf). nil means the worker converts on the processor only.
type workerGPU struct {
	Name   string `json:"name"`
	Family string `json:"family"`
}

// workerNow is the running job's file and latest step, as the Jobs list shows them.
type workerNow struct {
	JobID string       `json:"jobId"`
	File  string       `json:"file"`
	Step  *stepRefJSON `json:"step"`
}

// workerEncoderJSON is one encoder family as the page lists it: its label, the card it uses, whether its HEVC
// encoder passed, the plain reason when it did not, its codecs, and the files at once it runs. The array's order is
// the worker's preference. Families the worker does not have are not listed; the processor is always there.
type workerEncoderJSON struct {
	Family string            `json:"family"`
	Label  string            `json:"label"`
	Device *string           `json:"device"`
	Status string            `json:"status"`
	Reason *string           `json:"reason"`
	Codecs []workerCodecJSON `json:"codecs"`
	Slots  int               `json:"slots"`
}

// workerCodecJSON is one codec's encoder in a family and whether its test passed.
type workerCodecJSON struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

// hoursJSON is the worker's hours in the server's local time. From later than To runs overnight.
type hoursJSON struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// workerDetailJSON is the Worker page, as types.ts shapes WorkerDetail. This computer's worker takes
// every library, so its libraries and newLibraries are always empty.
type workerDetailJSON struct {
	workerJSON
	Hours        *hoursJSON          `json:"hours"`
	Libraries    []workerLibraryJSON `json:"libraries"`
	NewLibraries []newLibraryJSON    `json:"newLibraries"`
}

// workerLibraryJSON is one library a paired machine takes, as types.ts shapes WorkerLibrary: the
// library, where it is on that machine, what it may do there, and the folder test's state.
type workerLibraryJSON struct {
	LibraryID  string             `json:"libraryId"`
	Name       string             `json:"name"`
	ServerPath string             `json:"serverPath"`
	WorkerPath string             `json:"workerPath"`
	Mode       string             `json:"mode"`
	Test       workerPathTestJSON `json:"test"`
}

// workerPathTestJSON is where a folder test stands: at is when it started or ended.
type workerPathTestJSON struct {
	State   string  `json:"state"`
	At      *string `json:"at,omitempty"`
	Message string  `json:"message,omitempty"`
}

// newLibraryJSON is a library the worker's page shows as not taken yet.
type newLibraryJSON struct {
	LibraryID string `json:"libraryId"`
	Name      string `json:"name"`
}

// workerTestJSON is POST /workers/{id}/capabilities/test's answer (page 10): the run's id. What the run finds
// arrives as probe events on /api/v2/events.
type workerTestJSON struct {
	RunID string `json:"runId"`
}

// workerStore is the workers' settings: the one the program wired, or a store over the open database.
func (s *Server) workerStore(rs *Deps) *workers.Store {
	if rs.Workers != nil {
		return rs.Workers
	}
	return workers.Open(rs.DB)
}

func (s *Server) listWorkers(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	// The page is where a person sees a worker that vanished: its lapsed leases go back to waiting here,
	// as they do on the ticker and on the worker's own calls.
	s.sweepLeases(ctx)
	list, err := s.workerStore(rs).List(ctx)
	if err != nil {
		internalError(w)
		return
	}
	withLibraries, err := s.remoteStore(rs).AllLibraries(ctx)
	if err != nil {
		internalError(w)
		return
	}
	out := make([]workerJSON, 0, len(list))
	for _, wk := range list {
		row, err := s.workerRowWithLibraries(ctx, rs, wk, withLibraries)
		if err != nil {
			internalError(w)
			return
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	s.sweepLeases(r.Context())
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	detail, err := s.workerDetail(r.Context(), rs, wk)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// findWorker reads the {id} worker, or writes page 10's not-found answer.
func (s *Server) findWorker(w http.ResponseWriter, r *http.Request, rs *Deps) (workers.Worker, bool) {
	wk, err := s.workerStore(rs).Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, workers.ErrNotFound) {
		writeError(w, http.StatusNotFound, "worker_not_found", "That worker doesn't exist.", "", 0)
		return workers.Worker{}, false
	}
	if err != nil {
		internalError(w)
		return workers.Worker{}, false
	}
	return wk, true
}

// testWorkerCapabilities re-runs the encoder pass for a worker (page 10's Test the encoders). The pass runs in the
// background and the page watches the probe events; one run at a time, so a click while one is going gets that
// run's id rather than a second pass. This computer's pass runs here; a paired machine's runs there, and a machine
// whose hello did not say it can test is told to update rather than left waiting on a run it cannot run.
func (s *Server) testWorkerCapabilities(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	if !wk.Local {
		if offline, _, _ := s.workerPresence(r.Context(), rs, wk); offline {
			writeError(w, http.StatusConflict, "worker_offline",
				"This worker isn't connected to this computer, so its encoders can't be tested from here.", "", 0)
			return
		}
		// A machine that is here but whose build cannot run the test is told to update, rather than handed a run
		// it cannot hear about.
		if !s.canTestOf(wk.ID) {
			writeError(w, http.StatusUpgradeRequired, "update_worker",
				"Update this worker to "+s.version+".", "", 0)
			return
		}
		writeJSON(w, http.StatusOK, workerTestJSON{RunID: s.startRemoteTest(wk.ID, rs.now())})
		return
	}
	if rs.Cards == nil {
		writeError(w, http.StatusConflict, "encoder_test_unavailable", "This computer can't test its encoders.", "", 0)
		return
	}
	id := rs.Cards.TestRun(wk.ID)
	if id == "" {
		writeError(w, http.StatusConflict, "worker_busy",
			"The encoders are already being tested. The result is in the System log when it ends.", "", 0)
		return
	}
	writeJSON(w, http.StatusOK, workerTestJSON{RunID: id})
}

// workerRow is one worker's row: the settings, and the live state from the queue.
func (s *Server) workerRow(ctx context.Context, rs *Deps, wk workers.Worker) (workerJSON, error) {
	return s.workerRowWithLibraries(ctx, rs, wk, nil)
}

// workerRowWithLibraries is workerRow for a pass over many workers. withLibraries holds every machine's libraries, so
// that pass asks once; nil asks for this worker alone.
func (s *Server) workerRowWithLibraries(ctx context.Context, rs *Deps, wk workers.Worker, withLibraries map[string][]remote.WorkerLibrary) (workerJSON, error) {
	fams := s.workerFamilies(rs, wk)
	row := workerJSON{
		ID: wk.ID, Name: wk.Name, Hostname: wk.Hostname, Address: wk.Address, Local: wk.Local,
		State: "idle", Slots: workers.SumSlots(fams), GPU: workerGPUOf(fams), Encoders: encodersJSON(fams),
		Now: []workerNow{}, Update: s.updateOf(wk.ID),
	}
	if err := s.fillBuild(ctx, rs, wk, &row); err != nil {
		return workerJSON{}, err
	}
	ps, err := s.pauseState(ctx, rs, wk)
	if err != nil {
		return workerJSON{}, err
	}
	row.Paused, row.PausedGlobally, row.Finishing = ps.Paused, ps.PausedGlobally, ps.Finishing
	running, err := rs.Jobs.RunningAllFor(ctx, wk.ID)
	if err != nil {
		return workerJSON{}, err
	}
	for _, j := range running {
		j := j
		row.Now = append(row.Now, workerNow{
			JobID: strconv.FormatInt(j.ID, 10),
			File:  filepath.Base(j.Path),
			Step:  latestStepOf(ctx, rs.Events, rs.Workflows, j),
		})
	}
	if len(row.Now) > 0 {
		row.State = "converting"
	}
	if err := s.fillSpeed(ctx, rs, wk, &row); err != nil {
		return workerJSON{}, err
	}
	// A paired machine with no hello for a minute is offline, with the time it was last heard from
	// (page 10). This computer is never offline.
	if offline, since, _ := s.workerPresence(ctx, rs, wk); offline {
		row.State = "offline"
		row.Now = []workerNow{}
		row.Since = since
	}
	// Why a paired machine takes no work is live like its state: gone when it is offline, and this computer never
	// holds back (its own worker gate is not on this wire).
	if !wk.Local && row.State != "offline" {
		row.HoldingBack = s.holdingOf(wk.ID)
		// A paired machine takes work only from the libraries on its own list, and only from one that passed its
		// folder test, so with none it takes nothing and the row says which. A reason from the machine's hello wins,
		// and a paused worker already says why.
		if row.HoldingBack == nil && !row.Paused {
			libs, err := s.workerLibraries(ctx, rs, wk.ID, withLibraries)
			if err != nil {
				return workerJSON{}, err
			}
			row.HoldingBack = noLibraryReason(libs)
		}
	}
	// A run the page is waiting on ends when its machine goes away: there is no presence loop to say so, and the
	// row's own read is what keeps the page from waiting on a run that will never post again.
	if !wk.Local && row.State == "offline" {
		s.endRemoteTest(wk.ID, "", rs.now())
	}
	row.Test = s.workerTest(rs, wk)
	done, err := rs.Jobs.DoneSince(ctx, wk.ID, startOfDay(rs.now()))
	if err != nil {
		return workerJSON{}, err
	}
	row.DoneToday = done
	return row, nil
}

// fillBuild says which build the row's worker runs, against this server's, and when the server last heard from it.
// This computer is this server, so it is live now; a paired machine's build is what its last report (hello or join)
// said. A worker removed after the list read is an empty build, not a failed page: the forget can commit between the
// row read and here, and the next refresh drops the row.
func (s *Server) fillBuild(ctx context.Context, rs *Deps, wk workers.Worker, row *workerJSON) error {
	row.ServerVersion = s.version
	if wk.Local {
		v, now := s.version, rs.now().UTC().Format(time.RFC3339)
		row.Version, row.LastSeen = &v, &now
		return nil
	}
	line, err := s.remoteStore(rs).Build(ctx, wk.ID)
	if err != nil && !errors.Is(err, remote.ErrWorkerNotFound) {
		return err
	}
	if v := buildOf(line); v != "" {
		row.Version, row.OlderBuild = &v, v != s.version
	}
	last, ok, err := s.remoteStore(rs).Presence(ctx, wk.ID)
	if err != nil && !errors.Is(err, remote.ErrWorkerNotFound) {
		return err
	}
	if ok {
		at := last.UTC().Format(time.RFC3339)
		row.LastSeen = &at
	}
	return nil
}

// buildOf is the version part of a worker's X-SYP-Worker line, "<version>; api=<n>".
func buildOf(line string) string {
	v, _, _ := strings.Cut(line, "; api=")
	return strings.TrimSpace(v)
}

// setHolding keeps why a paired machine takes no work now, from each hello: a hello with none clears it. Only the
// codes the machine itself can know are kept (low_disk; a worker adds missing_tool when it has none), never the
// server's own no_libraries and no_usable_libraries, which a worker must not be able to claim. And only a sentence a
// page may show: a worker's words are shown to a person, so control characters go and the rest is capped (L-REM-6).
// This is the trust boundary.
func (s *Server) setHolding(workerID string, h *workerHoldingBackJSON) {
	var keep *workerHoldingBackJSON
	if h != nil && (h.Code == holdingLowDisk || h.Code == "missing_tool") {
		if message := holdingMessage(h.Message); message != "" {
			keep = &workerHoldingBackJSON{Code: h.Code, Message: message}
		}
	}
	s.holdsMu.Lock()
	defer s.holdsMu.Unlock()
	if keep == nil {
		delete(s.holds, workerID)
		return
	}
	if s.holds == nil {
		s.holds = map[string]workerHoldingBackJSON{}
	}
	s.holds[workerID] = *keep
}

// workerLibraries is the libraries on the paired machine's list. A worker list passes the lists it read once
// (withLibraries); one worker's row asks for its own.
func (s *Server) workerLibraries(ctx context.Context, rs *Deps, workerID string, withLibraries map[string][]remote.WorkerLibrary) ([]remote.WorkerLibrary, error) {
	if withLibraries != nil {
		return withLibraries[workerID], nil
	}
	return s.remoteStore(rs).Libraries(ctx, workerID)
}

// noLibraryReason is the reason a machine whose list decides it takes no work gives: no libraries at all, or
// libraries none of which passed its folder test (the rule the claim path skips by, WorkerLibrary.Usable). nil when
// one of them can take a job.
func noLibraryReason(libs []remote.WorkerLibrary) *workerHoldingBackJSON {
	if len(libs) == 0 {
		return &workerHoldingBackJSON{Code: holdingNoLibraries, Message: noLibrariesMessage}
	}
	for _, l := range libs {
		if l.Usable() {
			return nil
		}
	}
	return &workerHoldingBackJSON{Code: holdingNoUsableLibraries, Message: noUsableLibrariesMessage}
}

// holdingOf is what a worker's last hello said, if it said anything.
func (s *Server) holdingOf(workerID string) *workerHoldingBackJSON {
	s.holdsMu.Lock()
	defer s.holdsMu.Unlock()
	h, ok := s.holds[workerID]
	if !ok {
		return nil
	}
	return &h
}

// holdingMessage is a worker's sentence as the page may show it: control characters dropped, the edges trimmed,
// and at most 200 characters. Empty means there is nothing to show.
func holdingMessage(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// workerTest is where a worker's latest encoder test stands, or nil before the first run: this computer's from its
// detector, a paired machine's from the run the server is waiting on.
func (s *Server) workerTest(rs *Deps, wk workers.Worker) *workerTestStateJSON {
	if !wk.Local {
		st, ok := s.remoteTestState(wk.ID)
		if !ok {
			return nil
		}
		return st
	}
	if rs.Cards == nil {
		return nil
	}
	st, ok := rs.Cards.Test()
	if !ok {
		return nil
	}
	out := &workerTestStateJSON{RunID: st.RunID, Running: st.Running}
	if !st.FinishedAt.IsZero() {
		at := st.FinishedAt.UTC().Format(time.RFC3339)
		out.FinishedAt = &at
	}
	return out
}

// workerDetail is the Worker page's answer: the list row and the settings it can change.
func (s *Server) workerDetail(ctx context.Context, rs *Deps, wk workers.Worker) (workerDetailJSON, error) {
	row, err := s.workerRow(ctx, rs, wk)
	if err != nil {
		return workerDetailJSON{}, err
	}
	d := workerDetailJSON{workerJSON: row, Libraries: []workerLibraryJSON{}, NewLibraries: []newLibraryJSON{}}
	if wk.Hours != nil {
		d.Hours = &hoursJSON{From: wk.Hours.From, To: wk.Hours.To}
	}
	if wk.Local {
		return d, nil
	}
	// The page is where a person looks while a worker is away: a test that ran its minute out is
	// ended here, so it does not sit pending until the worker comes back.
	offline, _, _ := s.workerPresence(ctx, rs, wk)
	s.sweepPathTests(ctx, rs, wk.ID, !offline)
	libs, err := s.remoteStore(rs).Libraries(ctx, wk.ID)
	if err != nil {
		return workerDetailJSON{}, err
	}
	for _, l := range libs {
		row := workerLibraryJSON{
			LibraryID: strconv.FormatInt(l.LibraryID, 10), Name: l.Name, ServerPath: l.ServerPath,
			WorkerPath: l.WorkerPath, Mode: l.Mode, Test: workerPathTestJSON{State: l.Test.State, Message: l.Test.Message},
		}
		if !l.Test.At.IsZero() {
			at := l.Test.At.UTC().Format(time.RFC3339)
			row.Test.At = &at
		}
		d.Libraries = append(d.Libraries, row)
	}
	fresh, err := s.remoteStore(rs).NewLibraries(ctx, wk.ID)
	if err != nil {
		return workerDetailJSON{}, err
	}
	for _, l := range fresh {
		d.NewLibraries = append(d.NewLibraries, newLibraryJSON{LibraryID: strconv.FormatInt(l.LibraryID, 10), Name: l.Name})
	}
	return d, nil
}

// workerFamilies is the families the worker has, as the page lists them: this computer's from the detector's last
// pass, a paired machine's from its own report on pairing and each heartbeat. A worker that never reported lists the
// processor alone. The worker's setting decides the order and the slots.
func (s *Server) workerFamilies(rs *Deps, wk workers.Worker) []workers.Family {
	reports := wk.Report
	if wk.Local && rs.Cards != nil {
		if ans, ok := rs.Cards.Current(); ok {
			reports = hw.Reports(ans.Inventory)
		}
	}
	return workers.Resolve(wk.Encoders, reports, wk.Slots)
}

// encodersJSON is the workers' families as the read API carries them: the same array on the list and the detail.
func encodersJSON(fams []workers.Family) []workerEncoderJSON {
	out := make([]workerEncoderJSON, 0, len(fams))
	for _, f := range fams {
		e := workerEncoderJSON{Family: f.Family, Label: f.Label, Status: f.Status, Slots: f.Slots, Codecs: []workerCodecJSON{}}
		if f.Device != "" {
			device := f.Device
			e.Device = &device
		}
		if f.Reason != "" {
			reason := f.Reason
			e.Reason = &reason
		}
		for _, c := range f.Codecs {
			e.Codecs = append(e.Codecs, workerCodecJSON{Name: c.Name, OK: c.OK})
		}
		out = append(out, e)
	}
	return out
}

// workerGPUOf is the card the worker will encode on: the first working family in its order that is given slots, nil
// when it converts on the processor only. Page 10's gpu.family names that family.
func workerGPUOf(fams []workers.Family) *workerGPU {
	for _, f := range fams {
		if f.Family == cpuFamilyName || f.Status != hw.FamilyOK || f.Slots <= 0 {
			continue
		}
		name := hw.ProductName(encode.Family(f.Family))
		for _, c := range f.Codecs {
			if strings.HasPrefix(c.Name, "hevc") {
				name += " (" + c.Name + ")"
				break
			}
		}
		return &workerGPU{Name: name, Family: f.Family}
	}
	return nil
}

// cpuFamilyName is the processor's family in the read array.
const cpuFamilyName = "cpu"

// startOfDay is the moment today began in the server's local time, which is where "Done today" starts.
func startOfDay(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

// workerPatchJSON is PATCH /workers/{id}: the settings a change may carry. A missing key leaves its
// setting alone; the two nullable ones tell a missing key from a sent null.
type workerPatchJSON struct {
	Encoders  json.RawMessage `json:"encoders"`
	Hours     json.RawMessage `json:"hours"`
	Libraries json.RawMessage `json:"libraries"`
	// The settings per-family slots replace. A page from before the change still sends them; they are refused
	// rather than stored, so the two models never disagree.
	Slots          *int            `json:"slots"`
	GPUSlots       *int            `json:"gpuSlots"`
	PrimaryEncoder json.RawMessage `json:"primaryEncoder"`
}

func (s *Server) patchWorker(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	ctx := r.Context()
	wk, ok := s.findWorker(w, r, rs)
	if !ok {
		return
	}
	var p workerPatchJSON
	if !decode(w, r, &p) {
		return
	}
	// The libraries a paired machine takes, as the page saves them: the list replaces what it had.
	// This computer's worker takes every library, at the same paths, so a list for it is refused
	// rather than stored and ignored.
	if p.Libraries != nil && string(p.Libraries) != "null" {
		if wk.Local {
			writeError(w, http.StatusConflict, "local_worker", "This computer takes every library, at the same paths.", "", 0)
			return
		}
		wanted, ok := s.wantedLibraries(w, ctx, rs, p.Libraries)
		if !ok {
			return
		}
		waiting, _ := s.remoteStore(rs).PendingTests(ctx, wk.ID)
		if err := s.remoteStore(rs).SaveLibraries(ctx, wk.ID, wanted); err != nil {
			var invalid remote.InvalidLibrary
			if errors.As(err, &invalid) {
				writeError(w, http.StatusBadRequest, "invalid_setting", invalid.Message, invalid.Field, 0)
				return
			}
			internalError(w)
			return
		}
		dropReplacedProbes(waiting, wanted)
	}
	if p.Slots != nil {
		writeError(w, http.StatusBadRequest, "invalid_setting", "Files at once is the sum of the encoder slots now.", "slots", 0)
		return
	}
	if p.GPUSlots != nil {
		writeError(w, http.StatusBadRequest, "invalid_setting", "Graphics slots is set on each encoder now.", "encoders", 0)
		return
	}
	if p.PrimaryEncoder != nil {
		writeError(w, http.StatusBadRequest, "invalid_setting", "Each encoder's place in the list sets which is tried first now.", "encoders", 0)
		return
	}
	if p.Hours != nil {
		if string(p.Hours) == "null" {
			wk.Hours = nil
		} else {
			var h hoursJSON
			if err := json.Unmarshal(p.Hours, &h); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_setting", "Pick two different times. From later than To runs overnight.", "hours", 0)
				return
			}
			wk.Hours = &workers.Hours{From: h.From, To: h.To}
		}
	}
	if p.Encoders != nil {
		wanted, ok := s.wantedEncoders(w, rs, wk, p.Encoders)
		if !ok {
			return
		}
		wk.Encoders = workers.EncoderSetting{Custom: wanted}
	}
	if err := s.workerStore(rs).Save(ctx, wk); err != nil {
		var invalid *workers.InvalidError
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, "invalid_setting", invalid.Message, invalid.Field, 0)
			return
		}
		internalError(w)
		return
	}
	// The hours, the encoder order and the slots are saved: every page showing this worker refetches it
	// (live-events-api.md v4).
	s.changed(rs, events.KindWorkerChanged, wk.ID)
	// The hours or the files at once may have opened work the worker was holding: let every idle
	// slot look now rather than at its next tick.
	if rs.Wake != nil {
		rs.Wake()
	}
	detail, err := s.workerDetail(ctx, rs, wk)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// wantedLibraries reads PATCH {libraries}: the whole list the paired machine takes. Each entry is
// checked in the page's order — the library exists, the folder is a full path on that machine, the
// mode is one of the two — so the sentence names the first entry that is wrong.
func (s *Server) wantedLibraries(w http.ResponseWriter, ctx context.Context, rs *Deps, raw json.RawMessage) ([]remote.WantedLibrary, bool) {
	var in []struct {
		LibraryID  string `json:"libraryId"`
		WorkerPath string `json:"workerPath"`
		Mode       string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_setting", "That library list isn't in the form the page sends.", "libraries", 0)
		return nil, false
	}
	out := make([]remote.WantedLibrary, 0, len(in))
	for i, l := range in {
		field := func(name string) string { return "libraries[" + strconv.Itoa(i) + "]." + name }
		id, err := strconv.ParseInt(l.LibraryID, 10, 64)
		if err != nil || id < 1 {
			writeError(w, http.StatusBadRequest, "invalid_setting", "That library doesn't exist.", field("libraryId"), 0)
			return nil, false
		}
		if _, err := rs.Catalog.GetLibrary(ctx, id); err != nil {
			if errors.Is(err, library.ErrNotFound) {
				writeError(w, http.StatusBadRequest, "invalid_setting", "That library doesn't exist.", field("libraryId"), 0)
			} else {
				internalError(w)
			}
			return nil, false
		}
		workerPath := strings.TrimSpace(l.WorkerPath)
		// No folder is the no-mount library: this machine does not see the library's disk, so the source and the
		// result travel over the wire (proposal §3, "No mount"). Any other answer must be a full path.
		if workerPath != "" && !pathmap.Absolute(workerPath) {
			writeError(w, http.StatusBadRequest, "invalid_setting", "Enter the folder's full path on that machine.", field("workerPath"), 0)
			return nil, false
		}
		if l.Mode != remote.ModeRead && l.Mode != remote.ModeReadWrite {
			writeError(w, http.StatusBadRequest, "invalid_setting", "Pick read or read_write.", field("mode"), 0)
			return nil, false
		}
		out = append(out, remote.WantedLibrary{LibraryID: id, WorkerPath: workerPath, Mode: l.Mode})
	}
	return out, true
}

// wantedEncoders reads PATCH {encoders}: every family the worker has, exactly once, in the new preference order.
// An unknown family is invalid_encoder on that family; a missing or duplicate one is invalid_setting on the list; a
// slots count outside 0 to 16 is invalid_setting on that entry; and slots on a family whose test failed is refused,
// since the scheduler would never use it.
func (s *Server) wantedEncoders(w http.ResponseWriter, rs *Deps, wk workers.Worker, raw json.RawMessage) ([]workers.Encoder, bool) {
	listErr := func(message string) ([]workers.Encoder, bool) {
		writeError(w, http.StatusBadRequest, "invalid_setting", message, "encoders", 0)
		return nil, false
	}
	var in []struct {
		Family string `json:"family"`
		Slots  *int   `json:"slots"`
	}
	if string(raw) == "null" || json.Unmarshal(raw, &in) != nil {
		return listErr("List each encoder once, in the order they're tried.")
	}
	have := map[string]workers.Family{}
	for _, f := range s.workerFamilies(rs, wk) {
		have[f.Family] = f
	}
	seen := map[string]bool{}
	out := make([]workers.Encoder, 0, len(in))
	for i, e := range in {
		field := func(name string) string { return "encoders[" + strconv.Itoa(i) + "]." + name }
		fam, ok := have[e.Family]
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_encoder", "This worker has no such encoder.", field("family"), 0)
			return nil, false
		}
		if seen[e.Family] {
			return listErr("List each encoder once, in the order they're tried.")
		}
		seen[e.Family] = true
		if e.Slots == nil || *e.Slots < 0 || *e.Slots > 16 {
			writeError(w, http.StatusBadRequest, "invalid_setting", "Slots are 0 to 16.", field("slots"), 0)
			return nil, false
		}
		if *e.Slots > 0 && fam.Status == hw.FamilyFailing {
			writeError(w, http.StatusConflict, "encoder_not_working", "That encoder failed its test. Test the encoders, then try it again.", field("slots"), 0)
			return nil, false
		}
		out = append(out, workers.Encoder{Family: e.Family, Slots: *e.Slots})
	}
	if len(seen) != len(have) {
		return listErr("List each encoder once, in the order they're tried.")
	}
	return out, true
}
