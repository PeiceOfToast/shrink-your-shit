// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/sizes"
)

// The job half of a paired machine: ask for a job, keep its lease alive while the run goes, and report the result.
// The run itself is the flow engine here; what it leaves is a staged file the server commits, so this machine never
// renames an original (L-REM-3).

// ErrLeaseGone is the server saying the job is not this machine's any more: its lease ran out and the job went back
// to the queue. The run stops, nothing is reported, and the staging it made is removed.
var ErrLeaseGone = errors.New("this job isn't yours any more")

// ClaimEvery is how often an idle paired machine asks for a job.
const ClaimEvery = 5 * time.Second

// Runner runs one claimed job on this machine and answers its result; emit sends a line to the job's log as the run
// goes. A result with no verdict is one the machine does not report at all (a requeue or a stop): the job goes back
// to the queue when its lease runs out, and no try is counted. nil uses this machine's own run, the flow engine.
type Runner func(ctx context.Context, job ClaimedJob, emit func(Event)) Result

// progressWatch is the position of the encode that is running now, as the flow engine reports it: the run's
// goroutine writes it and the renew reads it. It is cleared when an encode ends, and the renew then carries no
// progress, so the stall watch never judges a run that is not converting — a long upload is not a frozen encode.
type progressWatch struct {
	mu sync.Mutex
	p  *Progress
}

// block is one of the flow engine's progress blocks: the encode's position so far.
func (w *progressWatch) block(mp media.Progress) {
	w.mu.Lock()
	w.p = &Progress{OutTimeUs: mp.OutTime.Microseconds(), Size: mp.TotalSize}
	w.mu.Unlock()
}

// clear marks the encode ended: between encodes there is no position to report.
func (w *progressWatch) clear() {
	w.mu.Lock()
	w.p = nil
	w.mu.Unlock()
}

// get is the position the next renew carries, or nil.
func (w *progressWatch) get() *Progress {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.p == nil {
		return nil
	}
	p := *w.p
	return &p
}

// Claim asks the server for the next job this machine may run. A nil job means there is none for it now.
func (c *Client) Claim(ctx context.Context) (*ClaimedJob, error) {
	base, err := baseURL(c.Address)
	if err != nil {
		return nil, err
	}
	req, err := c.call(ctx, http.MethodPost, base+"/api/worker/v2/claim", nil)
	if err != nil {
		return nil, err
	}
	var answer ClaimAnswer
	if err := c.do(req, &answer); err != nil {
		return nil, err
	}
	return answer.Job, nil
}

// Renew extends the lease and carries what the run has said since the last call, and where the encode has got to
// (nil when it is not encoding). ErrLeaseGone means the job went back to the queue: the run must stop.
func (c *Client) Renew(ctx context.Context, job ClaimedJob, events []Event, progress *Progress) error {
	base, err := baseURL(c.Address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(RenewCall{ID: job.ID, Attempt: job.Attempt, LeaseID: job.LeaseID, Events: events, Progress: progress})
	if err != nil {
		return err
	}
	req, err := c.call(ctx, http.MethodPost, base+"/api/worker/v2/renew", body)
	if err != nil {
		return err
	}
	var answer RenewAnswer
	return c.do(req, &answer)
}

// Finish reports the attempt's result and the lines that ended with it. ErrLeaseGone means the job is another
// worker's now; nothing the machine says is written. The call waits longer than every other: the server commits the
// staged file under its own bound before it records the result, and a worker that hung up first would leave a placed
// file with the job back in the queue (review #1003 re-review). A no-mount job's commit re-checks the uploaded file
// under the longer bound, so its finish waits past that instead.
func (c *Client) Finish(ctx context.Context, job ClaimedJob, res Result, events []Event) error {
	base, err := baseURL(c.Address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(FinishCall{ID: job.ID, Attempt: job.Attempt, LeaseID: job.LeaseID, Result: res, Events: events})
	if err != nil {
		return err
	}
	req, err := c.call(ctx, http.MethodPost, base+"/api/worker/v2/finish", body)
	if err != nil {
		return err
	}
	return c.doWith(c.httpFor(finishWaitFor(job)), req, nil)
}

// finishWaitFor is how long this machine waits for a finish's answer: past the server's own bound for this job's
// commit, with room for the record itself.
func finishWaitFor(job ClaimedJob) time.Duration {
	if job.Transfer != nil {
		return uploadFinishWait
	}
	return finishWait
}

// call makes one wire request: this machine's token, the version header, and a JSON body when there is one.
func (c *Client) call(ctx context.Context, method, url string, body []byte) (*http.Request, error) {
	var rdr *bytes.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	var req *http.Request
	var err error
	if rdr != nil {
		req, err = http.NewRequestWithContext(ctx, method, url, rdr)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req, err = http.NewRequestWithContext(ctx, method, url, nil)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	return req, nil
}

// workLoop asks for jobs until ctx ends, running them one at a time. A server that refuses this machine's token
// ends it for good; a network hiccup is said once and tried again.
func (c *Client) workLoop(ctx context.Context) {
	saidDown := false
	for {
		// An update the server asked for runs here, between jobs: the job the loop ran has finished, and nothing new is
		// claimed until the update has run or failed. A failure is reported on the next hello, and the loop goes back to work.
		if to := c.wantedUpdate(); to != "" {
			if err := c.applyUpdate(ctx, c.base, c.token, to); err != nil && ctx.Err() == nil {
				fmt.Fprintf(c.out(), "update: keeping this build: %v\n", err)
			}
			continue
		}
		// This machine does not take a job it cannot run: without ffmpeg or ffprobe every job would fail at its first
		// step, so it claims nothing and says which tool is missing. The Workers page hears the reason on the next
		// heartbeat, as it hears a full work folder.
		if why := toolsHolding(); why != nil {
			c.holding(why)
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.claimEvery()):
			}
			continue
		}
		// This machine does not take a job it cannot hold: a no-mount job's download and staging need room in the
		// work folder (L-REM-8). A folder that cannot be measured takes work; a job that cannot be downloaded then
		// says so in its own words. Either way the Workers page hears the reason on the next heartbeat.
		switch free, ok, err := c.roomForWork(); {
		case err != nil:
			// Unmeasurable: the job's own run is where that would show.
			c.holding(nil)
		case !ok:
			c.holding(&holdingWire{Code: "low_disk", Message: fmt.Sprintf(
				"Not taking work: %s free on %s, below the %s it keeps free.",
				sizes.Bytes(int64(free)), c.workDir(), sizes.Bytes(DefaultMinFree))})
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.claimEvery()):
			}
			continue
		default:
			c.holding(nil)
		}
		job, err := c.Claim(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			// The version gate and a refused token end the loop: claiming again would be refused the same way.
			if isUpdateRequired(err) || isRefusal(err) || errors.Is(err, ErrLeaseGone) {
				return
			}
			if !saidDown {
				fmt.Fprintf(c.out(), "work: the server didn't answer the claim (%v); trying again\n", err)
				saidDown = true
			}
		case job != nil:
			saidDown = false
			c.runOne(ctx, *job)
			continue // ask again at once: a queue is often not empty
		default:
			saidDown = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.claimEvery()):
		}
	}
}

// toolsHolding is why this machine can run nothing when ffmpeg or ffprobe is missing, or nil when both are there. It
// looks through the same resolver a run does, so the folder a person gave is the folder it checks.
func toolsHolding() *holdingWire {
	name := media.MissingTool()
	if name == "" {
		return nil
	}
	return &holdingWire{Code: "missing_tool", Message: "Not taking work: " + name + " not found."}
}

// runOne runs one job and reports it, renewing the lease meanwhile. A job whose lease was taken back stops: the run
// is cancelled, the staging it made is removed, and nothing is reported (L-REM-3).
func (c *Client) runOne(ctx context.Context, job ClaimedJob) {
	select {
	case c.jobSlot() <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-c.jobSlot() }()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	log := &eventLog{}
	done := make(chan Result, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- Result{Verdict: "fail", Reason: fmt.Sprintf("the run stopped on an internal error: %v", p),
					Code: "internal_error", FailedStep: "worker"}
			}
		}()
		done <- c.runner()(runCtx, job, log.add)
	}()
	renew := time.NewTicker(c.renewEvery())
	defer renew.Stop()
	report := func() {
		// A stop or a lost lease leaves only the staging to remove; the sweep puts the job back. A no-mount run
		// names no folder: its work folder went with the run.
		cancel()
		if r := <-done; r.Staged != nil && r.Staged.Folder != "" {
			os.RemoveAll(r.Staged.Folder)
		}
	}
	for {
		select {
		case <-ctx.Done():
			report()
			return
		case <-renew.C:
			events := log.take()
			if err := c.Renew(runCtx, job, events, c.watch.get()); err != nil {
				if ctx.Err() != nil || errors.Is(err, ErrLeaseGone) || isUpdateRequired(err) || isRefusal(err) {
					report()
					return
				}
				log.keep(events)
			}
		case r := <-done:
			if r.Verdict == "" {
				// A requeue or a stop: nothing is reported. The lease runs out and the job goes back once.
				return
			}
			if err := c.Finish(ctx, job, r, log.take()); err != nil {
				if errors.Is(err, ErrLeaseGone) {
					// The server will not commit what was left: remove it, as a lost lease always does. A no-mount
					// run names no folder: its work folder went with the run.
					if r.Staged != nil && r.Staged.Folder != "" {
						os.RemoveAll(r.Staged.Folder)
					}
					return
				}
				// Not retried: a finish that reached the server may have committed the file already, and a second
				// report would place nothing and could undo the job's own record. When the server recorded the
				// result it will not put the job back; only a finish that never reached it leaves the job to the
				// lease sweep.
				fmt.Fprintf(c.out(), "work: the result of %s could not be reported (%v)\n", job.Path, err)
			}
			return
		}
	}
}

// runner is the job runner in use: the client's own, or this machine's own run.
func (c *Client) runner() Runner {
	if c.Runner != nil {
		return c.Runner
	}
	return c.runJob
}

func (c *Client) claimEvery() time.Duration {
	if c.ClaimEvery > 0 {
		return c.ClaimEvery
	}
	return ClaimEvery
}

func (c *Client) renewEvery() time.Duration {
	if c.RenewEvery > 0 {
		return c.RenewEvery
	}
	return RenewEvery
}

// eventLog holds the run's lines between renews: the tick sends what has been said, and a result carries the rest.
type eventLog struct {
	mu  sync.Mutex
	got []Event
}

func (l *eventLog) add(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, e)
}

// take hands over the lines said so far.
func (l *eventLog) take() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.got
	l.got = nil
	return out
}

// keep puts back lines a failed renew did not deliver.
func (l *eventLog) keep(events []Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(events, l.got...)
}
