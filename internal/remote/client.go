// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// Client is the other machine's half of joining: ask to join the server, wait for Allow, keep the credential it is
// given in the work folder, then say hello every HeartbeatEvery and run the jobs the server gives it. A machine that
// has its credential resumes from it with no request.
type Client struct {
	Address string // the server to join, as the person typed it; empty resumes the saved credential
	Name    string // this machine's name; empty uses the host name
	Version string // the binary's version, sent in X-SYP-Worker
	HTTP    *http.Client
	Out     io.Writer

	// HeartbeatEvery, PollEvery, ClaimEvery and RenewEvery are the periods; zero takes the package constants.
	HeartbeatEvery time.Duration
	PollEvery      time.Duration
	ClaimEvery     time.Duration
	RenewEvery     time.Duration
	// Runner runs a claimed job; nil uses the flow engine, which transfers a no-mount job's file over the wire.
	Runner Runner
	// WorkDir is where a no-mount job's files wait while it runs; empty uses DefaultWorkDir. FlowRun runs the
	// stage-only flow behind a transfer; nil uses the engine.
	WorkDir string
	FlowRun FlowRunFunc
	// Answer answers what this machine's encoder detector found: the families its heartbeats report and the device
	// records its picker reads. nil starts the real detector at Run.
	Answer func() (hw.Answer, bool)
	// RunTest runs this machine's encoder pass for a run the server asks for in a hello's answer, telling it each
	// verdict and the finished pass. nil means this build cannot test here; the server is told the run is done with
	// no findings rather than left waiting. Run wires it to the detector it starts.
	RunTest func(runID string, onTest func(hw.Verdict), onDone func(hw.Answer)) bool
	// loopHook, when set, runs first in the job loop. nil in production; a test holds the loop here to check that Run
	// waits for the loop before it returns.
	loopHook func()
	// detector, when set, starts this machine's encoder detector in place of startDetector. nil in production; a test
	// holds a pass open here to check that Run waits for the detector before it returns.
	detector func(ctx context.Context, work string) *hw.Detector

	// token is the bearer token the server minted at Allow; every job call carries it.
	token string
	// testMu guards testRunID and testDone: the last run the server asked for, and whether its pass has finished.
	testMu sync.Mutex

	// The self-update state (update.go): updMu guards it. wanted is the server version a worker is to move to; failedTo and
	// failedAt say when an update last failed, so the same version is not tried again for an hour. exe and reexec are
	// replaced in tests.
	updMu sync.Mutex
	// jobSem is the job slot: a job holds it while it runs, and a gate-driven update takes it before it swaps the build,
	// so the heartbeat never re-execs a worker in the middle of a job. jobOnce makes it on first use.
	jobOnce   sync.Once
	jobSem    chan struct{}
	base      string // the server's address the run goes to, for the work loop's update
	upd       *UpdateState
	wanted    string
	failedTo  string
	failedAt  time.Time
	exe       func() (string, error)
	reexec    func(exe string, argv []string) error
	testRunID string
	testDone  bool
	// watch is where the run has got to, written by the run and carried by the renew (the stall watch, L-REM-5).
	watch progressWatch
	// holdMu guards holdBack: why this machine takes no work now, sent with every hello (page 10). nil takes
	// work.
	holdMu   sync.Mutex
	holdBack *holdingWire
	// slotsMu guards slots: the places per card family the last hello answer named (gpuSlots reads them).
	slotsMu sync.Mutex
	slots   map[encode.Family]int
}

// holding sets why this machine takes no work (nil when it takes work again), saying so in its log once per
// change. The figures are kept fresh even while the reason does not change, so a heartbeat always carries the
// room it has now.
func (c *Client) holding(why *holdingWire) {
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	code, had := "", ""
	if why != nil {
		code = why.Code
	}
	if c.holdBack != nil {
		had = c.holdBack.Code
	}
	if code != had {
		switch {
		case why != nil:
			fmt.Fprintln(c.out(), why.Message)
		default:
			fmt.Fprintln(c.out(), "work: taking work again.")
		}
	}
	c.holdBack = why
}

// holdingBack is what this machine's last hello said, or nil when it takes work.
func (c *Client) holdingBack() *holdingWire {
	c.holdMu.Lock()
	defer c.holdMu.Unlock()
	if c.holdBack == nil {
		return nil
	}
	why := *c.holdBack
	return &why
}

// ErrJoinRefused is a join the server would not take: a wrong or expired code, a refusal, or a
// token it no longer knows. The message is the server's own sentence, ready for the person.
type ErrJoinRefused struct {
	Message string
	// Code is the server's error code, when it sent one: a join's refusal is told apart by it (join_denied, join_expired).
	Code string
}

func (e *ErrJoinRefused) Error() string { return e.Message }

// ErrUpdateRequired is the version gate's answer (L-REM-2): this worker's api level is not the one the server
// speaks, so the server will not take its calls. The message is the server's own sentence, "Update this worker
// to <version>." when the call carried a token and the server named its version. Nothing here is retried: the
// worker stops claiming and stops, and the sentence is what the person sees.
type ErrUpdateRequired struct{ Message string }

func (e *ErrUpdateRequired) Error() string { return e.Message }

// removedError is the server saying this worker was removed: its message is the server's, and it is errors.Is
// ErrWorkerRemoved. A removal is a refusal the worker stops on, never one to retry.
type removedError struct{ Message string }

func (e *removedError) Error() string { return e.Message }

func (e *removedError) Is(target error) bool { return target == ErrWorkerRemoved }

// removedFrom reads the server's sentence from a worker_removed answer.
func removedFrom(we wireError) *removedError {
	message := we.Error.Message
	if message == "" {
		message = "This worker was removed by the server."
	}
	return &removedError{Message: message}
}

type wireError struct {
	Error struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		RetryAfter int    `json:"retryAfter"`
	} `json:"error"`
}

type joinAnswer struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	ExpiresAt string `json:"expiresAt"`
}

type stateAnswer struct {
	State    string `json:"state"`
	WorkerID string `json:"workerId"`
	Name     string `json:"name"`
	Token    string `json:"token"`
}

// Run joins this machine (or resumes its saved credential) and heartbeats until ctx ends. An error is something the
// person must fix (a denial, a refused token, no saved credential to resume); a network hiccup is retried.
func (c *Client) Run(ctx context.Context) error {
	return c.forgetIfRemoved(c.run(ctx))
}

// forgetIfRemoved answers a removed worker: its saved credential is deleted, so it does not resume with a token the
// server refuses, and the work folder is swept as at startup. The error carries the server's sentence.
func (c *Client) forgetIfRemoved(err error) error {
	var removed *removedError
	if !errors.As(err, &removed) {
		return err
	}
	work := c.workDir()
	if rerr := os.Remove(credentialPath(work)); rerr != nil && !os.IsNotExist(rerr) {
		return &removedError{Message: removed.Message + " Its saved credential could not be deleted (" + rerr.Error() + ")."}
	}
	_ = SweepWork(work)
	return &removedError{Message: removed.Message + " Its saved credential was deleted."}
}

func (c *Client) run(ctx context.Context) error {
	out := c.out()
	// The work folder holds a no-mount job's bytes while it runs. It is made now, and what an earlier process left
	// in it goes: those runs are over, and their folders would only take up room. The credential file is not a run.
	work := c.workDir()
	if err := os.MkdirAll(work, 0o700); err != nil {
		fmt.Fprintf(out, "join: the work folder %s could not be made (%v); a job that needs it will not run\n", work, err)
	} else if err := SweepWork(work); err != nil {
		fmt.Fprintf(out, "join: the work folder %s could not be cleaned (%v)\n", work, err)
	}
	saved, has, err := LoadCredential(work)
	if err != nil {
		return err
	}
	if c.Address == "" {
		// No --join: the saved credential names the server, and the run goes there for every call (the job and transfer
		// calls read c.Address). A request still waiting is polled below, and asked again when the server has lost it.
		if !has || saved.Server == "" || (saved.Token == "" && saved.PendingID == "") {
			return ErrNotJoined
		}
		c.Address = saved.Server
	}
	base, err := baseURL(c.Address)
	if err != nil {
		return err
	}
	if has && saved.Token != "" && saved.Server == base {
		fmt.Fprintf(out, "join: resuming as %s on %s\n", saved.Name, saved.Server)
		return resumed(c.start(ctx, base, saved.Token, work), work, base)
	}
	machine := saved.MachineID
	if !has || machine == "" {
		if machine, err = newMachineID(); err != nil {
			return err
		}
	}
	// A request sent before a restart is polled first: allowed, it is taken; gone, a new one is sent below.
	if has && saved.Token == "" && saved.PendingID != "" && saved.Server == base {
		fmt.Fprintf(out, "join: waiting for the request sent earlier\n")
		state, ok, err := c.pending(ctx, base, joinAnswer{ID: saved.PendingID, Secret: saved.PendingSecret})
		if err != nil {
			return err
		}
		if ok {
			return c.finishJoin(ctx, base, state, machine, work)
		}
	}
	// Nothing saved yet to lose: the machine id is kept before the first request, so a denied or restarted machine
	// keeps it. A credential for another server is left alone until this join is allowed.
	if !has || saved.Token == "" {
		if err := SaveCredential(work, Credential{Server: base, MachineID: machine}); err != nil {
			return fmt.Errorf("this machine's id could not be saved in %s (%v)", work, err)
		}
	}
	name := c.Name
	if strings.TrimSpace(name) == "" {
		if host, err := os.Hostname(); err == nil {
			name = host
		} else {
			name = "this computer"
		}
	}
	fmt.Fprintf(out, "join: asking %s to join (this computer's name is %s)\n", base, name)
	answer, err := c.ask(ctx, base, name, machine)
	if err != nil {
		return err
	}
	// The request is saved with the machine id before anyone answers it, so a restart while it waits polls it. A saved
	// token for another server is not written over: it stays until this join is allowed.
	if !has || saved.Token == "" {
		if err := SaveCredential(work, Credential{Server: base, MachineID: machine,
			PendingID: answer.ID, PendingSecret: answer.Secret}); err != nil {
			return fmt.Errorf("the join request could not be saved in %s (%v)", work, err)
		}
	}
	fmt.Fprintln(out, "join: waiting for this computer to allow it")
	state, err := c.wait(ctx, base, answer)
	if err != nil {
		return err
	}
	return c.finishJoin(ctx, base, state, machine, work)
}

// pending polls a saved join request. Allowed: its state is returned with ok. Not found or expired: ok is false and the
// caller sends a new request. Denied, or any other refusal, stands as the error.
func (c *Client) pending(ctx context.Context, base string, p joinAnswer) (stateAnswer, bool, error) {
	state, err := c.wait(ctx, base, p)
	var refused *ErrJoinRefused
	switch {
	case err == nil:
		return state, true, nil
	case errors.As(err, &refused) && (refused.Code == "join_not_found" || refused.Code == "join_expired"):
		return stateAnswer{}, false, nil
	default:
		return stateAnswer{}, false, err
	}
}

// finishJoin saves the allowed worker's token and starts it.
func (c *Client) finishJoin(ctx context.Context, base string, state stateAnswer, machine, work string) error {
	fmt.Fprintf(c.out(), "join: allowed; this worker is %s\n", state.Name)
	if err := SaveCredential(work, Credential{Server: base, WorkerID: state.WorkerID, Name: state.Name,
		Token: state.Token, MachineID: machine}); err != nil {
		return fmt.Errorf("the server allowed this worker, but its credential could not be saved in %s (%v); join again to get a new one", work, err)
	}
	return c.start(ctx, base, state.Token, work)
}

// start runs a joined machine with its token: the detector, the job loop beside the heartbeat, and the heartbeat itself.
func (c *Client) start(ctx context.Context, base, token, work string) error {
	c.token = token
	c.base = base
	c.sweepBuildTemps()
	// Everything this run starts lives under run, which is cancelled when the heartbeat ends. start waits for it before
	// it returns, so nothing from this run outlives the call that made it.
	run, stop := context.WithCancel(ctx)
	defer stop()
	// The encoders the server lists for this machine are what its own tests found (the encoders API doc): the
	// detector runs in the background from here, and the first heartbeat that has its pass carries the list. The
	// same detector is what runs a test the page asks for (page 10's Test the encoders at a paired machine).
	var det *hw.Detector
	if c.Answer == nil {
		start := c.detector
		if start == nil {
			start = startDetector
		}
		if d := start(run, work); d != nil {
			det = d
			c.Answer, c.RunTest = d.Current, d.RunTest
		}
	}
	// A machine without a tool says so from its first hello, rather than looking idle while it claims nothing.
	c.holding(toolsHolding())
	// The jobs are claimed beside the heartbeat: a long encode must not stop this machine saying it is alive, and a
	// job keeps its own lease alive while the heartbeat goes.
	var loops sync.WaitGroup
	loops.Add(1)
	go func() {
		defer loops.Done()
		if c.loopHook != nil {
			c.loopHook()
		}
		c.workLoop(run)
	}()
	err := c.heartbeat(run, base, token)
	stop()
	loops.Wait()
	if det != nil {
		det.Wait()
	}
	return err
}

// ask posts this machine's name, what it runs on, the encoder families it appears to have, and its machine id.
func (c *Client) ask(ctx context.Context, base, name, machine string) (joinAnswer, error) {
	body, err := json.Marshal(map[string]any{
		"name": name, "os": runtime.GOOS, "arch": runtime.GOARCH, "version": c.Version,
		"encoders": joinEncoders(), "machineId": machine,
	})
	if err != nil {
		return joinAnswer{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/worker/v2/join", bytes.NewReader(body))
	if err != nil {
		return joinAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-SYP-Worker", c.protocol())
	var answer joinAnswer
	if err := c.do(req, &answer); err != nil {
		return joinAnswer{}, err
	}
	if answer.ID == "" || answer.Secret == "" {
		return joinAnswer{}, errors.New("the server answered a join without a request")
	}
	return answer, nil
}

// wait polls until the person allows or denies the request, the request runs out, or ctx ends. A
// server that does not answer is tried again; a refusal is returned for good.
func (c *Client) wait(ctx context.Context, base string, answer joinAnswer) (stateAnswer, error) {
	poll := c.PollEvery
	if poll <= 0 {
		poll = JoinPollEvery
	}
	saidTrouble := false
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/worker/v2/join/"+answer.ID, nil)
		if err != nil {
			return stateAnswer{}, err
		}
		req.Header.Set("X-SYP-Join", answer.Secret)
		req.Header.Set("X-SYP-Worker", c.protocol())
		var state stateAnswer
		err = c.do(req, &state)
		switch {
		case err == nil && state.State == "allowed":
			return state, nil
		case err == nil:
			saidTrouble = false
		case ctx.Err() != nil:
			return stateAnswer{}, ctx.Err()
		case isUpdateRequired(err) || isRefusal(err):
			return stateAnswer{}, err
		default:
			if !saidTrouble {
				fmt.Fprintf(c.out(), "join: the server didn't answer (%v); trying again\n", err)
				saidTrouble = true
			}
		}
		select {
		case <-ctx.Done():
			return stateAnswer{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// helloAnswer is what a hello's answer carries.
type helloAnswer struct {
	WorkerID  string         `json:"workerId"`
	Name      string         `json:"name"`
	PathTests []pathTestWire `json:"pathTests"`
	// FamilySlots is the places per card family the paired worker has, as the Workers page shows them. Absent from an
	// older server: the worker then gives each card family one place.
	FamilySlots map[encode.Family]int `json:"familySlots,omitempty"`
	// Test asks this machine to run the page's encoder test; nil when none is going.
	Test *TestAsk `json:"test,omitempty"`
	// ServerVersion is the server's version: a worker whose own differs updates to it (update.go).
	ServerVersion string `json:"serverVersion,omitempty"`
}

// sayHello sends one hello, carrying why this machine takes no work now (null when it does), the encoder families
// its detector found (none until a test pass finishes), and that this build understands a test ask (canTest), and
// reads the answer.
func (c *Client) sayHello(ctx context.Context, base, token string) (helloAnswer, error) {
	reports, _ := c.reports()
	payload, err := json.Marshal(struct {
		HoldingBack *holdingWire      `json:"holdingBack"`
		Encoders    []hw.FamilyReport `json:"encoders,omitempty"`
		CanTest     bool              `json:"canTest,omitempty"`
		Update      *UpdateState      `json:"update,omitempty"`
	}{c.holdingBack(), reports, true, c.updateReport()})
	if err != nil {
		return helloAnswer{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/worker/v2/hello", bytes.NewReader(payload))
	if err != nil {
		return helloAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	var answer helloAnswer
	err = c.do(req, &answer)
	if err == nil {
		c.setSlots(answer.FamilySlots)
	}
	return answer, err
}

// setSlots keeps the places the hello answer named (nil when it named none).
func (c *Client) setSlots(slots map[encode.Family]int) {
	c.slotsMu.Lock()
	defer c.slotsMu.Unlock()
	c.slots = slots
}

// heartbeat says hello now and every HeartbeatEvery. A refused token ends it for good; anything else
// is tried again on the next beat.
func (c *Client) heartbeat(ctx context.Context, base, token string) error {
	every := c.HeartbeatEvery
	if every <= 0 {
		every = HeartbeatEvery
	}
	saidUp, saidDown := false, false
	for {
		answer, err := c.sayHello(ctx, base, token)
		switch {
		case err == nil:
			saidDown = false
			c.noteServerVersion(answer.ServerVersion)
			for _, p := range answer.PathTests {
				c.runPathTest(ctx, base, token, p)
			}
			if answer.Test != nil {
				c.runAskedTest(ctx, base, token, answer.Test.RunID)
			}
			if !saidUp {
				fmt.Fprintf(c.out(), "join: online; this worker says hello every %s. Press Ctrl-C to stop.\n", every)
				saidUp = true
			}
		case ctx.Err() != nil:
			return nil
		case isUpdateRequired(err):
			// The version gate refused this worker: take the server's build and restart. The server refuses renew and
			// finish as well while the gate holds, so a running job is stopped at its next renew (runOne), its lease
			// runs out, and the server puts it back; the update runs once runOne has returned. When the update fails,
			// the failure is said and the refusal stands as the final stop (exit 3).
			if gerr := c.updateFromGate(ctx, base, token); gerr != nil {
				if ctx.Err() != nil {
					return nil // a stop while the update waited is a clean exit, not the refusal
				}
				fmt.Fprintf(c.out(), "update: %v\n", gerr)
				return err
			}
			return errRestarted
		case isRefusal(err):
			return err
		default:
			if !saidDown {
				fmt.Fprintf(c.out(), "join: the server didn't answer the heartbeat (%v); trying again\n", err)
				saidDown = true
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// runAskedTest runs the encoder test a hello's answer asked for, once: the pass's verdicts go back as this
// machine's probe calls and its end carries the families it found. A run whose pass has finished is not run again;
// a later hello still asking for it gets the end re-sent, so a lost post does not leave the server waiting.
func (c *Client) runAskedTest(ctx context.Context, base, token, runID string) {
	if runID == "" {
		return
	}
	c.testMu.Lock()
	asked, finished := c.testRunID == runID, c.testDone
	c.testMu.Unlock()
	switch {
	case asked && finished:
		reports, _ := c.reports()
		c.postProbe(ctx, base, token, ProbeCall{RunID: runID, Done: true, Encoders: reports})
		return
	case asked:
		return
	}
	c.markTest(runID, false)
	if c.RunTest == nil {
		c.markTest(runID, true)
		reports, _ := c.reports()
		c.postProbe(ctx, base, token, ProbeCall{RunID: runID, Done: true, Encoders: reports})
		return
	}
	started := c.RunTest(runID, func(v hw.Verdict) {
		c.postProbe(ctx, base, token, ProbeCall{RunID: runID, Encoder: v.Encoder, Family: string(v.Family),
			Available: v.Available, Reason: v.Reason})
	}, func(a hw.Answer) {
		c.markTest(runID, true)
		c.postProbe(ctx, base, token, ProbeCall{RunID: runID, Done: true, Encoders: hw.Reports(a.Inventory)})
	})
	if !started {
		// A pass is already going (the startup one, say): forget the id so a later hello asks again.
		c.forgetTest(runID)
	}
}

// markTest keeps the last run the server asked for, and whether its pass has finished.
func (c *Client) markTest(runID string, done bool) {
	c.testMu.Lock()
	defer c.testMu.Unlock()
	c.testRunID, c.testDone = runID, done
}

// forgetTest drops a run whose pass could not start, so the next hello's ask is a fresh one.
func (c *Client) forgetTest(runID string) {
	c.testMu.Lock()
	defer c.testMu.Unlock()
	if c.testRunID == runID {
		c.testRunID, c.testDone = "", false
	}
}

// postProbe sends one encoder test result to the server. A failed post is not retried here: the heartbeat carries
// the report already, and a hello that still asks for the run makes the client send its end again.
func (c *Client) postProbe(ctx context.Context, base, token string, in ProbeCall) {
	payload, err := json.Marshal(in)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/worker/v2/probe", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	_ = c.do(req, nil)
}

// startDetector tests this machine's encoders in the background, under the work folder, so every heartbeat can say
// which families work and what the picker may use (the encoders API doc), and runs a test the page asks for. A
// folder that cannot be made leaves the machine without a report, which lists the processor alone on the server.
func startDetector(ctx context.Context, work string) *hw.Detector {
	dir := filepath.Join(work, "encoders")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	d := hw.NewDetector(
		media.MediaFuncs{ProbeFunc: media.Probe, RunFunc: media.Run, CaptureFunc: media.Capture},
		dir,
		hw.Candidates(hw.ReadRenderNodes("/sys/class/drm", "/dev/dri"), hw.ReadNVIDIA("/dev")),
		nil,
	).WithDevices()
	d.Start(ctx)
	return d
}

// reports is the encoder family list a heartbeat carries: what the detector found, once a pass has finished.
func (c *Client) reports() ([]hw.FamilyReport, bool) {
	if c.Answer == nil {
		return nil, false
	}
	ans, ok := c.Answer()
	if !ok {
		return nil, false
	}
	return hw.Reports(ans.Inventory), true
}

// do sends req with the client's own timeout and decodes a JSON answer.
func (c *Client) do(req *http.Request, v any) error {
	return c.doWith(c.http(), req, v)
}

// doWith sends req with cl and decodes a JSON answer. A non-2xx answer becomes an ErrJoinRefused carrying the
// server's sentence, or a plain error for a status that may pass (a 5xx, a dropped connection).
func (c *Client) doWith(cl *http.Client, req *http.Request, v any) error {
	res, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var we wireError
		if res.StatusCode == http.StatusConflict {
			// The job calls' 409 is lease_gone: the run this machine holds is not its any more. Any other 409 (a join
			// that is already waiting, say) carries its own sentence and is read below like any other refusal.
			if json.Unmarshal(body, &we) != nil || we.Error.Code == "" || we.Error.Code == "lease_gone" {
				return ErrLeaseGone
			}
		}
		if res.StatusCode == http.StatusUpgradeRequired && json.Unmarshal(body, &we) == nil && we.Error.Code == "update_worker" {
			// The version gate: asking again cannot help, so this is its own answer rather than a refusal to retry.
			message := we.Error.Message
			if message == "" {
				message = "Update this worker to the server's version."
			}
			return &ErrUpdateRequired{Message: message}
		}
		if json.Unmarshal(body, &we) == nil && we.Error.Code == "worker_removed" {
			return removedFrom(we)
		}
		if json.Unmarshal(body, &we) == nil && we.Error.Message != "" {
			if res.StatusCode == http.StatusTooManyRequests {
				// A rate limit is not a stop: the request is only too soon. A plain error ends the run with exit 1, and the
				// service starts it again.
				return fmt.Errorf("the server is limiting requests: %s", we.Error.Message)
			}
			if res.StatusCode < 500 {
				return &ErrJoinRefused{Message: we.Error.Message, Code: we.Error.Code}
			}
			return errors.New(we.Error.Message)
		}
		return fmt.Errorf("the server answered %d", res.StatusCode)
	}
	if v == nil {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("the server's answer is not JSON: %w", err)
	}
	return nil
}

// resumed answers a saved credential the server refused: the person is told how to join again. The file is left
// alone here; a removed worker's file is deleted by the removal's own answer.
func resumed(err error, work, server string) error {
	var refused *ErrJoinRefused
	if !errors.As(err, &refused) {
		return err
	}
	return &ErrJoinRefused{Message: refused.Message + " Delete " + credentialPath(work) +
		" and join again: under the service, run sudo systemctl start syp-worker after deleting it; by hand, run syp worker --join " +
		server}
}

// isRefusal says whether err is the server saying stop.
func isRefusal(err error) bool {
	var refused *ErrJoinRefused
	var removed *removedError
	return errors.As(err, &refused) || errors.As(err, &removed)
}

// isUpdateRequired says whether err is the version gate's answer: this build is not the one the server speaks.
func isUpdateRequired(err error) bool {
	var update *ErrUpdateRequired
	return errors.As(err, &update)
}

// StopsForGood says whether err is a worker's final stop: the server refused it, removed it, or wants an update, or it
// has no credential to resume. A supervisor must not restart such a worker, since it would only be told the same.
// Anything else (a dropped network, a crash) is worth a restart.
func StopsForGood(err error) bool {
	return errors.Is(err, ErrNotJoined) || isRefusal(err) || isUpdateRequired(err)
}

func (c *Client) protocol() string {
	v := c.Version
	if v == "" {
		v = "dev"
	}
	return fmt.Sprintf("%s; api=%d", v, Protocol)
}

func (c *Client) out() io.Writer {
	if c.Out != nil {
		return c.Out
	}
	return os.Stderr
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// httpFor is the client a call that waits past the default timeout uses: the one in hand, with its timeout raised
// to wait when it is shorter. A call that must outlast the server's own bound uses it (review #1003 re-review).
func (c *Client) httpFor(wait time.Duration) *http.Client {
	base := c.http()
	if base.Timeout <= 0 || base.Timeout >= wait {
		return base
	}
	one := *base
	one.Timeout = wait
	return &one
}
