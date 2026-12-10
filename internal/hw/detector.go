// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package hw

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// Emitter is the event bus as the detector uses it.
type Emitter interface {
	Emit(events.Event) error
}

// Detect proves each candidate in turn, one test at a time (L-HW-1). It stops early when ctx ends.
func Detect(ctx context.Context, m media.Media, dir string, cands []Candidate) Inventory {
	return detect(ctx, m, dir, cands, nil)
}

// detect is Detect, telling onTest each verdict as its test ends. A cancelled test has no verdict, so onTest never
// hears about one.
func detect(ctx context.Context, m media.Media, dir string, cands []Candidate, onTest func(Verdict)) Inventory {
	inv := Inventory{At: time.Now().UTC()}
	proven := map[encode.Family]bool{}
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		v := ProveOn(ctx, m, dir, c, proven[c.Family])
		if ctx.Err() != nil {
			// The pass was cancelled during this test: its answer is not a finding. Drop it, and the pass.
			break
		}
		if v.Available {
			proven[c.Family] = true
		}
		inv.Verdicts = append(inv.Verdicts, v)
		if onTest != nil {
			onTest(v)
		}
	}
	settleQSVRuntime(&inv)
	return inv
}

// Answer is one finished pass: the inventory, and the device records for the encoders it found. A
// picker gates the full pipeline and the ten-bit and HDR card rungs on those records (L-HW-11).
type Answer struct {
	Inventory Inventory
	Devices   []DeviceRecord
}

// TestState is where the latest run the person asked for stands (page 10's Test the encoders). The startup pass has
// no run id, so it is not one of these.
type TestState struct {
	RunID      string
	Running    bool
	FinishedAt time.Time // zero until the run has finished
}

// Detector runs detection in the background (L-HW-3). Start returns at once; Current serves the last finished pass
// until a new pass ends, and a failing pass replaces it like any other.
type Detector struct {
	m       media.Media
	dir     string
	cands   []Candidate
	bus     Emitter
	devices bool
	pauses  *Pauses // where a run the person asked for records what works; nil records nothing

	mu      sync.Mutex
	base    context.Context // the lifetime a run the person asked for uses; the first Start sets it
	cur     Answer
	has     bool
	running bool
	passes  sync.WaitGroup // one for each pass started, done when its goroutine returns
	runs    int
	runID   string // the id of the pass running now, when a person asked for it
	test    TestState
	hasTest bool   // a run the person asked for has existed
	wake    func() // told when a pass finishes: what a worker's files at once resolves from has changed
}

// NewDetector makes a detector over the candidates. bus may be nil, in which case nothing is reported.
func NewDetector(m media.Media, dir string, cands []Candidate, bus Emitter) *Detector {
	return &Detector{m: m, dir: dir, cands: cands, bus: bus}
}

// WithDevices makes a pass probe each encoder it finds, so Current also answers what each card can
// really do (L-HW-2). Without it a pass keeps the inventory only.
func (d *Detector) WithDevices() *Detector {
	d.devices = true
	return d
}

// WithPauses makes a run the person asked for record each encoder that works there, so its failure count starts
// again. A pause that is already running keeps its time (pause.go's rule for a success); a failed test is no job
// attempt, so it is not recorded at all.
func (d *Detector) WithPauses(p *Pauses) *Detector {
	d.pauses = p
	return d
}

// WithWake tells f when a pass has finished. A finished pass changes what a worker's files at once resolves from
// (the families it found), so its idle slots should look now rather than at their next tick. The startup pass has
// no run id and sends the page nothing, and it must still wake the worker.
func (d *Detector) WithWake(f func()) *Detector {
	d.mu.Lock()
	d.wake = f
	d.mu.Unlock()
	return d
}

// Start begins a pass in the background and returns at once. A call while a pass is running does nothing. The first
// call's context is also the lifetime of a run the person asks for later (page 10's Test the encoders).
func (d *Detector) Start(ctx context.Context) {
	d.mu.Lock()
	if d.base == nil {
		d.base = ctx
	}
	if d.running {
		d.mu.Unlock()
		return
	}
	d.running = true
	d.passes.Add(1)
	d.mu.Unlock()
	go d.pass(ctx, "", "", nil, nil)
}

// TestRun starts a pass over the encoders for the worker and returns the run's id at once (page 10's Test the
// encoders). Each encoder tested is one probe event in the log, and the finished pass is what Current serves from
// then on. One run at a time per worker: a second ask while a run is going is that run, so two clicks do not test
// twice. An ask while the startup pass is going answers "", since that pass has no id to promise.
func (d *Detector) TestRun(workerID string) string {
	d.mu.Lock()
	if d.running {
		id := d.runID
		d.mu.Unlock()
		return id
	}
	d.runs++
	d.runID = strconv.Itoa(d.runs)
	id := d.runID
	ctx := d.base
	d.running = true
	d.passes.Add(1)
	d.test, d.hasTest = TestState{RunID: id, Running: true}, true
	d.mu.Unlock()
	go d.pass(ctx, id, workerID, nil, nil)
	return id
}

// RunTest runs one pass for an encoder test another computer asked for, telling onTest each verdict and onDone the
// finished pass, so the caller can send what the pass found back. It returns at once; false means a pass was
// already going, and the caller may ask again later. The pass updates Current like any other, so the report this
// machine's heartbeats carry is the one the test found. A pass cancelled before it ends calls neither: its verdicts
// are no finding, and the caller's run is left to end another way.
func (d *Detector) RunTest(runID string, onTest func(Verdict), onDone func(Answer)) bool {
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		return false
	}
	ctx := d.base
	d.running = true
	d.passes.Add(1)
	d.mu.Unlock()
	go d.pass(ctx, runID, "", onTest, onDone)
	return true
}

// pass is runPass as a goroutine's work: it is counted by passes, so Wait can see it end.
func (d *Detector) pass(ctx context.Context, runID, workerID string, tell func(Verdict), done func(Answer)) {
	defer d.passes.Done()
	d.runPass(ctx, runID, workerID, tell, done)
}

// Wait returns once every pass this detector started has ended. A pass ends soon after the context it was started
// with is cancelled, so a caller cancels first and then waits.
func (d *Detector) Wait() { d.passes.Wait() }

// runPass is one background pass: the tests, the device probes, and the answer Current serves. A run has an id, and
// reports each verdict as a probe event of that run; tell and done, when set, carry the same findings to a caller
// outside this machine (a server that asked for the test).
func (d *Detector) runPass(ctx context.Context, runID, workerID string, tell func(Verdict), done func(Answer)) {
	if ctx == nil {
		ctx = context.Background()
	}
	var onTest func(Verdict)
	if runID != "" {
		onTest = func(v Verdict) {
			d.probe(v, runID, workerID)
			if v.Available && d.pauses != nil {
				d.recordSuccess(ctx, v, workerID)
			}
			if tell != nil {
				tell(v)
			}
		}
	}
	inv := detect(ctx, d.m, d.dir, d.cands, onTest)
	var devices []DeviceRecord
	if d.devices && ctx.Err() == nil {
		for _, v := range inv.Verdicts {
			if ctx.Err() != nil {
				break
			}
			if !v.Available {
				continue
			}
			devices = append(devices, Probe(ctx, d.m, d.dir, v.Candidate))
		}
	}
	if ctx.Err() != nil {
		// A cancelled pass is incomplete: the last finished pass stays.
		d.mu.Lock()
		d.running, d.runID = false, ""
		d.finishTestLocked(runID)
		d.mu.Unlock()
		return
	}
	d.mu.Lock()
	prev, had := d.cur, d.has
	next := Answer{Inventory: inv, Devices: devices}
	d.cur, d.has, d.running, d.runID = next, true, false, ""
	d.finishTestLocked(runID)
	wake := d.wake
	d.mu.Unlock()
	d.report(inv)
	if wake != nil {
		wake()
	}
	// A test the person asked for that changed the families is said on the app's stream, so an open Workers page
	// re-reads the worker (the encoders API doc). A startup pass changes no page that was already open.
	if runID != "" && familyStatesChanged(prev, had, next) {
		d.encodersChanged(workerID)
	}
	if done != nil {
		done(next)
	}
}

// familyStatesChanged says whether a finished pass changed what the page lists: a family appeared or went, or its
// status, reason, device or codecs changed.
func familyStatesChanged(prev Answer, had bool, next Answer) bool {
	if !had {
		return true
	}
	return !reflect.DeepEqual(Reports(prev.Inventory), Reports(next.Inventory))
}

// encodersChanged tells an open page that the worker's families changed.
func (d *Detector) encodersChanged(workerID string) {
	if d.bus == nil {
		return
	}
	_ = d.bus.Emit(events.Event{
		Kind: events.KindWorkerEncoders, Level: events.LevelInfo, Source: "hw",
		Code: "encoders.changed", WorkerID: workerID,
		Message: "The encoders this worker found changed.",
		Data:    map[string]any{"workerId": workerID},
	})
}

// probe is one encoder's result as page 10's probe event: the log line in words, with the run's id and the finding in
// the event's data. The streamed line has no data field, so a page follows a run through worker.test rather than the
// events.
func (d *Detector) probe(v Verdict, runID, workerID string) {
	if d.bus == nil {
		return
	}
	message := v.Encoder + ": passed its test"
	data := map[string]any{"runId": runID, "encoder": v.Encoder, "available": v.Available}
	if !v.Available {
		message = v.Encoder + ": failed its test: " + v.Reason
		data["reason"] = v.Reason
	}
	_ = d.bus.Emit(events.Event{Kind: events.KindProbe, Level: events.LevelInfo, Source: "hw", Code: "encoder.probe",
		WorkerID: workerID, Message: message, Data: data})
}

// recordSuccess tells the pause rules an encoder the person tested works: its failure count starts again. A store
// that cannot be written is said in the log rather than ending the run.
func (d *Detector) recordSuccess(ctx context.Context, v Verdict, workerID string) {
	if _, err := d.pauses.Record(ctx, workerID, v.Family, true); err != nil && d.bus != nil {
		_ = d.bus.Emit(events.Event{Kind: events.KindWarning, Level: events.LevelWarn, Source: "hw",
			Code: "encoder.state", WorkerID: workerID,
			Message: "The encoder test's result could not be saved: " + err.Error()})
	}
}

// finishTestLocked marks the run the person asked for as finished. The caller holds d.mu.
func (d *Detector) finishTestLocked(runID string) {
	if runID == "" || d.test.RunID != runID {
		return
	}
	d.test.Running, d.test.FinishedAt = false, time.Now().UTC()
}

// Test returns where the latest run the person asked for stands. ok is false before the first such run; the startup
// pass is not one, since it has no id to wait for.
func (d *Detector) Test() (TestState, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.test, d.hasTest
}

// Current returns the last finished pass. ok is false until one has finished.
func (d *Detector) Current() (Answer, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cur, d.has
}

// report writes the pass as one System log line: the available encoders, and why each other one is not.
func (d *Detector) report(inv Inventory) {
	if d.bus == nil {
		return
	}
	_ = d.bus.Emit(events.Event{
		Kind: events.KindNote, Level: events.LevelInfo, Source: "hw", Code: "encoders.tested",
		Message: Summary(inv),
	})
}

// Summary is the one-line answer for a pass: each available encoder, then each one that is not with its reason.
func Summary(inv Inventory) string {
	var ok, bad []string
	for _, v := range inv.Verdicts {
		if v.Available {
			ok = append(ok, v.Encoder)
		} else {
			bad = append(bad, fmt.Sprintf("%s not available: %s", v.Encoder, v.Reason))
		}
	}
	parts := []string{}
	if len(ok) > 0 {
		parts = append(parts, "available: "+strings.Join(ok, ", "))
	} else {
		parts = append(parts, "no graphics encoder is available")
	}
	parts = append(parts, bad...)
	return strings.Join(parts, "; ")
}
