// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shrink-your-shit/shrink-your-shit/internal/jobs"
	"github.com/shrink-your-shit/shrink-your-shit/internal/media"
	"github.com/shrink-your-shit/shrink-your-shit/internal/rules"
	"github.com/shrink-your-shit/shrink-your-shit/internal/worker"
)

// Converter is what this worker converts with.
type Converter struct {
	Exec            media.Exec
	FFmpeg, FFprobe string
	Work            string // its folder for downloads and new files
	// MinFree is the free space this worker keeps for itself: it takes no lease below it (orch-lead
	// 13:28Z Q4), and gives back a lease whose file wouldn't fit.
	MinFree uint64
	// FreeSpace says a folder's free bytes (worker.DiskFree; tests replace it).
	FreeSpace func(string) (uint64, error)
}

// Poll is how long a worker with nothing to do waits before it asks again.
var Poll = 5 * time.Second

// PlanPoll is how often it asks whether a leased job's plan is ready.
var PlanPoll = 2 * time.Second

func (c *Client) request(ctx context.Context, method, path string, body io.Reader, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.Server, "/")+"/api/worker/v1/"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-SYP-Worker", fmt.Sprintf("%s; api=%d", c.Version, APILevel))
	req.Header.Set("Authorization", "Bearer "+c.Token)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	h := c.HTTP
	if h == nil {
		h = &http.Client{}
	}
	return h.Do(req)
}

func apiErr(res *http.Response) error {
	var e struct {
		Error struct{ Code, Message string }
	}
	json.NewDecoder(res.Body).Decode(&e)
	if e.Error.Message == "" {
		e.Error.Message = res.Status
	}
	return &APIError{Status: res.StatusCode, Code: e.Error.Code, Message: e.Error.Message}
}

// Lease is a job this worker leased.
type Lease struct {
	ID  string
	Job struct {
		ID          string
		Name        string
		Bytes       int64
		DurationSec float64
	}
	// Primary is the server's main encoder for this worker: cpu, or a graphics encoder its report passed. nil from
	// a server that doesn't send one: this worker converts on the processor.
	Primary *string `json:"primaryEncoder"`
}

// Lease asks for one job; nil when there is none.
func (c *Client) Lease(ctx context.Context) (*Lease, error) {
	var out struct{ Lease *Lease }
	if err := c.call(ctx, "lease", map[string]any{"slots": 1}, &out); err != nil {
		return nil, err
	}
	return out.Lease, nil
}

// leaseGone: the lease ended (the job went back to the queue): drop the work and ask for new work.
func leaseGone(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == "lease_gone"
}

// sweepLeases removes the lease folders an earlier run of this worker left in work (a test CT: one killed
// with kill -9 left ~180 MB). It runs before Work takes a lease, when this worker holds none (it takes
// one at a time, and removes each lease's folder when it ends). Only folders named like a lease id (24
// hex digits) go, never a link or anything else in work.
func sweepLeases(work string) {
	entries, err := os.ReadDir(work)
	if err != nil {
		return // no folder yet: nothing left over
	}
	for _, e := range entries {
		if !e.IsDir() || !isLeaseID(e.Name()) { // a symlink is not a dir entry here
			continue
		}
		if err := os.RemoveAll(filepath.Join(work, e.Name())); err != nil {
			log.Printf("couldn't remove a leftover lease folder %s: %v", e.Name(), err)
		} else {
			log.Printf("removed a leftover lease folder %s (from an earlier run)", e.Name())
		}
	}
}

func isLeaseID(name string) bool {
	if len(name) != 24 {
		return false
	}
	for _, r := range name {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// Work leases and converts jobs until ctx ends, one at a time (the heartbeats run beside it, in Run).
func (c *Client) Work(ctx context.Context, cv Converter) {
	sweepLeases(cv.Work)
	for ctx.Err() == nil {
		did, err := c.workOne(ctx, cv)
		var ae *APIError
		if errors.As(err, &ae) && (ae.Code == "worker_token" || ae.Code == "update_worker" || ae.Code == "https_required") {
			return // Run says why
		}
		if err != nil && ctx.Err() == nil && !leaseGone(err) {
			log.Printf("work: %v", err)
		}
		if !did || err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(Poll):
			}
		}
	}
}

func (cv Converter) free() uint64 {
	f := cv.FreeSpace
	if f == nil {
		f = worker.DiskFree
	}
	n, err := f(cv.Work)
	if err != nil {
		return 0
	}
	return n
}

// workOne leases one job and does it; did is false when there was nothing to do.
func (c *Client) workOne(ctx context.Context, cv Converter) (did bool, err error) {
	if err := os.MkdirAll(cv.Work, 0o700); err != nil {
		return false, err
	}
	if free := cv.free(); free < cv.MinFree { // no room: no lease, and it says why (#174 QA e)
		c.holding(fmt.Sprintf("Not taking work: %s free on %s, below the %s it keeps free (--min-free-gb).", gb(free), cv.Work, gb(cv.MinFree)))
		return false, nil
	}
	c.holding("")
	l, err := c.Lease(ctx)
	if err != nil || l == nil {
		return false, err
	}
	outer := ctx
	ctx, cancel := context.WithCancel(outer) // the work stops when the lease is given back (keepLease)
	defer cancel()
	defer c.keepLease(ctx, l, cancel)()
	defer func() { // a stop for a lease given back is not an error: the server has the job
		if outer.Err() == nil && ctx.Err() != nil {
			err = nil
		}
	}()
	dir := filepath.Join(cv.Work, filepath.Base(l.ID))
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return true, err
	}
	if cv.free() < uint64(l.Job.Bytes)+worker.SpaceNeeded(l.Job.Bytes)+cv.MinFree { // its copy and the new file
		log.Printf("%s doesn't fit in %s: given back", l.Job.Name, cv.Work)
		return true, c.call(ctx, "leases/"+l.ID+"/release", map[string]any{}, nil)
	}
	log.Printf("job %s: %s", l.Job.ID, l.Job.Name)
	pl, err := c.plan(ctx, l)
	if err != nil {
		return true, err
	}
	snap, subs := pl.Snapshot, pl.Subtitles
	src := filepath.Join(dir, "source"+filepath.Ext(l.Job.Name))
	if pl.SourceOnWorker != "" { // V7c: read it through the shared folder, not downloaded
		if _, err := os.Stat(pl.SourceOnWorker); err == nil {
			src = pl.SourceOnWorker
		} else {
			c.note(ctx, l, "Reading the original through the shared folder didn't work, so it was downloaded instead: "+err.Error())
		}
	}
	if src != pl.SourceOnWorker {
		if err := c.download(ctx, l, src); err != nil {
			return true, err
		}
	}
	ext := filepath.Ext(l.Job.Name)
	if snap.Plan.Container != "" {
		ext = "." + snap.Plan.Container
	}
	out := filepath.Join(dir, "new"+ext)
	stderr, ran, speed, err := c.convert(ctx, cv, l, snap, src, out)
	if err != nil {
		if leaseGone(err) || ctx.Err() != nil {
			return true, err
		}
		return true, c.report(ctx, l, failureReport(err, stderr, ran))
	}
	// The main video is judged by the encoder this worker ran (a card makes another depth than the
	// processor for the same plan); the server judges the uploaded file by the same one, from the
	// arguments reported below.
	if snap.Source != nil {
		snap.Expect.MainVideo = snap.Plan.MainVideoRules(*snap.Source, rules.GraphicsEncoderIn(ran, snap.Plan.Video.Index))
	}
	checkStart := time.Now()
	score, info, err := worker.CheckResult(ctx, cv.Exec, cv.FFmpeg, cv.FFprobe, snap, src, out)
	steps := checkSteps(checkStart, score, err) // the job's check step, as the server keeps a local one (Q1)
	if err != nil {
		var k *worker.KeptError
		if errors.As(err, &k) {
			body := map[string]any{"kept": k.Reason, "kept_code": k.Code, "stderr": stderr, "steps": steps, "args": ran}
			// the probe the check read: the job's output_info (foundation slice 4). A worker built before
			// that field sends none, and the server's own check measures the uploaded file instead.
			if info.Video() != nil {
				body["info"] = info
			}
			return true, c.report(ctx, l, body)
		}
		return true, c.report(ctx, l, map[string]any{"ok": false, "message": "the checks didn't finish: " + err.Error(), "stderr": stderr, "steps": steps, "args": ran})
	}
	var sum string
	var size int64
	if pl.StageOnWorker != "" { // V7c: write it into the run's staged file through the shared folder
		if sum, size, err = copyInto(out, pl.StageOnWorker); err != nil {
			c.note(ctx, l, "Writing the new file through the shared folder didn't work, so it was uploaded instead: "+err.Error())
		}
	}
	if pl.StageOnWorker == "" || err != nil {
		if sum, size, err = c.upload(ctx, l, out, "video", 0); err != nil {
			return true, err
		}
	}
	subSums := map[string]string{}
	for k := 0; k < subs; k++ {
		s, _, err := c.upload(ctx, l, rules.StagedSrt(out, k), "sub", k)
		if err != nil {
			return true, err
		}
		subSums[strconv.Itoa(k)] = s
	}
	log.Printf("job %s: converted and checked; the server puts it in place", l.Job.ID)
	body := map[string]any{"ok": true, "sha256": sum, "bytes": size, "subs": subSums, "stderr": stderr, "steps": steps, "args": ran}
	if info.Video() != nil {
		body["info"] = info
	}
	addSpeed(body, speed) // F7: the server remembers this worker's speed for the encoder it ran
	return true, c.report(ctx, l, body)
}

// failureReport is what a failed conversion sends: its words, ffmpeg's lines and the arguments that ran, and
// the file-type refusal's code when ffmpeg says what the new file's type supports (slice 15), so the server
// stores settings_rejected. A converter the system stopped (out of memory, killed) carries the killed code, so
// the server retries it as it does a local one: the report is words, so it cannot see the signal. A worker
// built before this sends the same report without a code.
func failureReport(err error, stderr string, ran []string) map[string]any {
	body := map[string]any{"ok": false, "message": err.Error(), "stderr": stderr, "args": ran}
	if _, ok := jobs.HeaderSupport(stderr); ok {
		body["code"] = jobs.ReasonSettingsRejected
	} else if worker.KilledBySignal(err) {
		body["code"] = jobs.ReasonKilled
	}
	var hs *hardwareStop
	if errors.As(err, &hs) { // the Convert step's choice stopped it: plain words, not retried (W7 round 2)
		body["code"] = jobs.ReasonHardwareChoice
	}
	return body
}

// checkSteps is the job's check step for a report: the picture score when the check ran, none otherwise.
func checkSteps(started time.Time, score *worker.CheckScore, verr error) []jobs.RunStep {
	if score == nil {
		return []jobs.RunStep{}
	}
	outcome := "ok"
	if verr != nil {
		outcome = "failed"
	}
	passed := score.Passed
	return []jobs.RunStep{{Index: 1, Name: "check", StartedAt: started.UTC().Format(time.RFC3339),
		TookMs: time.Since(started).Milliseconds(), Outcome: outcome, CheckScore: &score.Score, CheckMin: &score.Min, CheckPassed: &passed}}
}

// Plan is a leased job's plan, as the server made it.
type Plan struct {
	Snapshot                      rules.Snapshot
	Subtitles                     int
	SourceOnWorker, StageOnWorker string // V7c: through a shared folder; "" = transfer
}

// RenewEvery is how often a worker renews a lease it holds between its reports (well inside jobs.LeaseFor).
var RenewEvery = 10 * time.Second

// keepLease renews l every RenewEvery until the returned stop is called. The download, the checks and the
// upload report nothing, so without this a slow one loses the lease and the job runs again (the local
// worker renews its lease the same way, on a ticker). Asking for the plan renews the lease and changes nothing.
// When the server answers lease_gone, lost is called: the work for the lease stops.
func (c *Client) keepLease(ctx context.Context, l *Lease, lost func()) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(RenewEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				res, err := c.request(ctx, http.MethodGet, "leases/"+l.ID+"/plan", nil, nil)
				if err != nil {
					continue // a failed renewal is tried again at the next tick
				}
				gone := res.StatusCode >= 300 && leaseGone(apiErr(res)) // a 409 is an answer, not a success
				res.Body.Close()
				if gone {
					lost() // the server gave the lease back: the work stops now, and reports nothing
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

// plan waits for the server to make the job's plan (asking renews the lease).
func (c *Client) plan(ctx context.Context, l *Lease) (Plan, error) {
	for {
		res, err := c.request(ctx, http.MethodGet, "leases/"+l.ID+"/plan", nil, nil)
		if err != nil {
			return Plan{}, err
		}
		switch res.StatusCode {
		case http.StatusOK:
			var out Plan
			err := json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			return out, err
		case http.StatusAccepted:
			res.Body.Close()
		default:
			err := apiErr(res)
			res.Body.Close()
			return Plan{}, err
		}
		select {
		case <-ctx.Done():
			return Plan{}, ctx.Err()
		case <-time.After(PlanPoll):
		}
	}
}

// note adds a line to the job's run log on the server.
func (c *Client) note(ctx context.Context, l *Lease, text string) {
	log.Printf("job %s: %s", l.Job.ID, text)
	c.call(ctx, "leases/"+l.ID+"/note", map[string]any{"text": text}, nil)
}

// noteFell tells the server a graphics encoder failed and the processor converts the file: the server records
// the job's fall-back step and counts it toward pausing that encoder.
func (c *Client) noteFell(ctx context.Context, l *Lease, encoder, reason string) {
	text := fmt.Sprintf("%s failed (%s); converted on the processor", encoder, reason)
	log.Printf("job %s: %s", l.Job.ID, text)
	c.call(ctx, "leases/"+l.ID+"/note", map[string]any{"text": text,
		"encoderFell": map[string]string{"encoder": encoder, "reason": reason}}, nil)
}

// noteWorked tells the server a graphics encoder converted a file, so its run of failures ends.
func (c *Client) noteWorked(ctx context.Context, l *Lease) {
	c.call(ctx, "leases/"+l.ID+"/note", map[string]any{"encoderWorked": true}, nil)
}

// copyInto writes the file at from into the existing file at to (the run's staged file, through a
// shared folder: never a new file, so the server's identity check holds), and returns its SHA-256 and
// size.
func copyInto(from, to string) (string, int64, error) {
	in, err := os.Open(from)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_TRUNC, 0) // no O_CREATE: only the staged file the run made
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// download fetches the original into to, going on from what is there after an interruption.
func (c *Client) download(ctx context.Context, l *Lease, to string) error {
	for try := 0; ; try++ {
		have := int64(0)
		if st, err := os.Stat(to); err == nil {
			have = st.Size()
		}
		hdr := map[string]string{}
		if have > 0 {
			hdr["Range"] = "bytes=" + strconv.FormatInt(have, 10) + "-"
		}
		res, err := c.request(ctx, http.MethodGet, "leases/"+l.ID+"/source", nil, hdr)
		if err == nil && res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
			if res.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0 { // it is all here
				res.Body.Close()
				return nil
			}
			err = apiErr(res)
			res.Body.Close()
			return err
		}
		if err == nil {
			flag := os.O_WRONLY | os.O_CREATE | os.O_APPEND
			if res.StatusCode == http.StatusOK { // the whole file again
				flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			}
			var f *os.File
			if f, err = os.OpenFile(to, flag, 0o600); err == nil {
				_, err = io.Copy(f, res.Body)
				if cerr := f.Close(); err == nil {
					err = cerr
				}
			}
			res.Body.Close()
			if err == nil {
				return nil
			}
		}
		if ctx.Err() != nil || try >= 5 {
			return fmt.Errorf("downloading the original: %w", err)
		}
		time.Sleep(time.Second)
	}
}

// convert runs the plan's ffmpeg, reporting progress (which renews the lease). Its rungs are worker.Attempt's: the
// graphics encoder first (encoderArgs), then the processor when the graphics encoder fails in a way the processor can
// fix. It also returns the ffmpeg arguments that ran (the processor's after a graphics encoder fell back), so the job
// log records the command that was executed, and how fast it went (F7), measured on this computer.
func (c *Client) convert(ctx context.Context, cv Converter, l *Lease, snap rules.Snapshot, src, out string) (string, []string, encodeSpeed, error) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// the server judges the encode for its stall stop between "converting" (sent at the start, then with the
	// position every ProgressEvery) and "checking" (sent when the encode ends): the checks and the upload
	// that follow report nothing, so they must not count (orch-lead 19:13Z)
	report := func(body map[string]any) error {
		return c.call(cctx, "leases/"+l.ID+"/progress", body, nil)
	}
	args, enc, note := encoderArgs(snap.Plan, l.Primary, c.Caps, snap.Source, src, out)
	if note != "" {
		c.note(ctx, l, note)
	}
	if enc == "" && snap.Plan.Video.Hardware == "only" && !snap.Plan.Video.Copy { // no card can take the file: refused before ffmpeg runs
		return "", nil, encodeSpeed{}, &hardwareStop{words: worker.HardwareOnlyNoEncoderWords, err: errors.New("no graphics encoder for this file")}
	}
	if !snap.Plan.Video.Copy { // the same Chosen line the local worker logs (a copy is not encoded, so no line)
		why := "" // the processor was chosen: the note above says why, and this line does not repeat it (as local)
		if enc != "" {
			why = enc + " passed its test on this computer and can do this file"
		}
		c.note(ctx, l, worker.ChosenLine(snap.Plan, enc, args, why))
	}
	if e := report(map[string]any{"stage": "converting", "outTimeUs": 0, "encoder": enc}); leaseGone(e) {
		return "", args, encodeSpeed{}, e
	}
	rep := &encodeReports{label: enc, out: out, duration: l.Job.DurationSec}
	send := func(body map[string]any) { // a lost lease stops the encode
		if e := report(body); leaseGone(e) {
			rep.lose(e)
			cancel()
		}
	}
	var last time.Time     // the throttle of the progress reports (the progress callback's own)
	ranAt := time.Time{}   // when the rung that ran started (F7)
	ranFrames := int64(-1) // the last frame count it reported (-1: none)
	run := func(_ context.Context, rargs []string) (string, error) {
		rep.startRung()
		ranAt, ranFrames = time.Now(), -1
		// close alone is not enough: select can take a ready tick after the close, so the tick's last report could land
		// after the encode's end. Wait for the goroutine to exit before the run returns.
		stopTick, tickDone := make(chan struct{}), make(chan struct{})
		defer func() { close(stopTick); <-tickDone }()
		go func() { defer close(tickDone); rep.tick(stopTick, ProgressEvery, send) }()
		// The raw log: worker.Attempt reads its error lines once (media.ErrorLines), as the local worker does.
		return media.Transcode(cctx, cv.Exec, cv.FFmpeg, rargs, l.Job.DurationSec, func(p media.Progress) {
			if p.Ended { // progress=end: the file is written and the encode is over; "checking", as at exit (slice 12b)
				rep.end()
				send(map[string]any{"stage": "checking"})
				return
			}
			ranFrames = p.Frame
			if time.Since(last) < ProgressEvery {
				return
			}
			last = time.Now()
			body := rep.moved(p.OutTimeUS) // the position, the encoder on the live label, and the new file's size
			if p.Frame >= 0 {              // frames and bytes keep an encode alive when its position is frozen (the server judges them)
				body["frame"] = p.Frame
			}
			if p.TotalSize > 0 {
				body["totalSize"] = p.TotalSize
			}
			if l.Job.DurationSec > 0 {
				body["percent"] = p.Percent // a length we don't know has no percent
			}
			send(body)
		})
	}
	failed := "" // the graphics encoder that failed, for the server's note when the processor converts the file
	res := worker.Attempt(cctx, worker.AttemptInput{Plan: snap.Plan, SrcPath: src, Tmp: out,
		First: worker.Rung{Args: args, Encoder: enc}}, run, worker.AttemptHooks{
		OnRung: func(r worker.Rung) {
			rep.setLabel(r.Encoder) // the live label names the processor now
			report(map[string]any{"stage": "converting", "outTimeUs": 0, "encoder": r.Encoder})
		},
		Failed:  func(r worker.Rung, _ string, _ error) { failed = r.Encoder },
		Stopped: func() bool { return rep.lost() != nil },
	})
	args = res.Args
	stderr, err := res.Errors, res.Err
	if err != nil && enc != "" && !res.Fell && rep.lost() == nil {
		if words := worker.HardwareStopWords(snap.Plan.Video, err); words != "" { // the card's failure stands: plain words, not retried
			err = &hardwareStop{words: words, err: err}
		}
	}
	if err == nil && rep.lost() == nil {
		if res.Fell {
			c.noteFell(ctx, l, failed, res.FellReason) // the processor converted it, so the graphics encoder was the fault
		} else if res.Encoder != "" {
			c.noteWorked(ctx, l) // the graphics encoder converted the file: its run of failures ends
		}
	}
	if g := rep.lost(); g != nil {
		return stderr, args, encodeSpeed{}, g
	}
	report(map[string]any{"stage": "checking"}) // the encode ended (also when it failed): no longer judged
	// F7: this computer's own clock and ffmpeg's frames, for the server's remembered speeds. The server's
	// clock around this call also counts the transfers, so it cannot measure the encode.
	speed := encodeSpeed{}
	if err == nil && !snap.Plan.Video.Copy && l.Job.DurationSec > 0 {
		speed = measureSpeed(l.Job.DurationSec, time.Since(ranAt).Seconds(), ranFrames, rules.VideoEncoderIn(args, snap.Plan.Video.Index))
	}
	return stderr, args, speed, err
}

// minEncodeSecs floors a measured encode's time. The Windows clock can read 0 for a run that finished at once
// (a test's fake exec does), and a real encode never takes this little, so the floor changes no real speed.
const minEncodeSecs = 0.001

// measureSpeed is one finished encode's figures (F7): the job's length over the time it took, and the frames
// per second when ffmpeg reported a count (frames < 0 means none).
func measureSpeed(durationSec, secs float64, frames int64, encoder string) encodeSpeed {
	secs = max(secs, minEncodeSecs)
	sp := encodeSpeed{encoder: encoder, speed: durationSec / secs}
	if frames > 0 {
		sp.fps = float64(frames) / secs
	}
	return sp
}

// addSpeed puts the encode's figures in a success report (F7), for the server's remembered speeds. Nothing
// measured it (a copy, or an encode that failed): the report carries none.
func addSpeed(body map[string]any, sp encodeSpeed) {
	if sp.encoder == "" {
		return
	}
	body["encoder"], body["speed"], body["fps"] = sp.encoder, sp.speed, sp.fps
}

// encodeSpeed is how fast one finished encode ran (F7), for the server's remembered speeds: the encoder the
// command named, the realtime multiple of the job's length, and the average frames per second (0 when ffmpeg
// did not report them). The zero value is "nothing measured it": a copy, a failure, an older worker.
type encodeSpeed struct {
	encoder string
	speed   float64
	fps     float64
}

// encodeReports is what an encode's converting reports share: the encoder on the live label, the position and
// whether it is the file's length (the finishing step), whether the encode has ended (progress=end), and the
// lease's loss. The finishing step prints no progress line (a faststart rewrite), so tick reports the new file's
// size on its own while the position is at the length: the server judges that growth (slice 12b).
type encodeReports struct {
	mu       sync.Mutex
	label    string
	out      string
	duration float64
	outUS    float64
	atEnd    bool
	ended    bool
	gone     error
	// sendMu serializes the finishing reports against progress=end. Lock order: sendMu before mu, never the reverse
	// (a send that answers lease_gone takes mu, so it must run with sendMu held and mu free).
	sendMu sync.Mutex
}

// startRung clears the state of one ffmpeg run (a rung of the attempt ladder).
func (r *encodeReports) startRung() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outUS, r.atEnd, r.ended = 0, false, false
}

func (r *encodeReports) setLabel(enc string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.label = enc
}

// moved records the position and returns the converting report for it.
func (r *encodeReports) moved(outUS float64) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outUS, r.atEnd = outUS, worker.ReachedEnd(outUS, r.duration)
	return r.reportLocked()
}

// reportLocked is the converting report at the current position; the new file's size is in it when it can be read.
func (r *encodeReports) reportLocked() map[string]any {
	body := map[string]any{"stage": "converting", "outTimeUs": r.outUS, "encoder": r.label}
	if fi, err := os.Stat(r.out); err == nil {
		body["outputBytes"] = fi.Size()
	}
	return body
}

// end records progress=end: nothing after it is a converting report. It takes sendMu too, so a finishing report
// that is being sent finishes first and none starts after this returns.
func (r *encodeReports) end() {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
}

// lose records that the lease is gone (the job went back to the queue).
func (r *encodeReports) lose(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gone == nil {
		r.gone = err
	}
}

func (r *encodeReports) lost() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gone
}

// tick reports the finishing step every every, while the position is at the file's length and the encode has not
// ended. The report is built under mu and sent after it is released: a send that answers lease_gone calls lose,
// which takes mu. sendMu keeps a send from running past end's "checking" (sendMu is taken before mu, always).
func (r *encodeReports) tick(stop <-chan struct{}, every time.Duration, send func(map[string]any)) {
	t := time.NewTicker(max(every, 10*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			r.sendMu.Lock()
			if body := r.finishingReport(); body != nil {
				send(body)
			}
			r.sendMu.Unlock()
		}
	}
}

// finishingReport is the report tick sends: the finishing step's position and size, or nil when the position is
// not at the file's length or the encode has ended.
func (r *encodeReports) finishingReport() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.atEnd || r.ended {
		return nil
	}
	return r.reportLocked()
}

// encoderArgs is the ffmpeg arguments for a plan on this worker: its main encoder's for the plan's format when
// this worker's own test passed it (rules.EncoderWhy gives the reason it did not, as the local worker picks), else the processor. enc is the
// graphics encoder used ("" for the processor); note is for the job log when the processor is used because of
// one ("" for the processor by choice, and for a server that sends no main encoder).
func encoderArgs(plan rules.Plan, main *string, caps []map[string]any, source *media.Info, src, out string) (args []string, enc, note string) {
	if plan.Video.Hardware == "cpu" && !plan.Video.Copy { // the Convert step says never the graphics card
		return plan.FFmpegArgs(src, out), "", "Processor only, as the Convert step says"
	}
	if main == nil || plan.Video.Copy {
		return plan.FFmpegArgs(src, out), "", ""
	}
	// The snapshot's source is the server's probe of the original: a 10-bit SDR file needs a 10-bit encoder
	// too, not only an HDR one (rules.NeedsTenBit). Nil (an older server, or a plan sent without it): the plan decides.
	need10 := rules.NeedsTenBit(plan, source)
	want, why := rules.EncoderWhy(plan.Video.Codec, *main, need10, plan.Video.HDR, caps)
	if want == "" {
		return plan.FFmpegArgs(src, out), "", rules.FallbackNote(plan.Video, why)
	}
	if args, ok := plan.FFmpegArgsWith(src, out, want); ok {
		return args, want, ""
	}
	return plan.FFmpegArgs(src, out), "", rules.FallbackNote(plan.Video, fmt.Sprintf("encoder %s can't do this file", want))
}

// ProgressEvery is how often a converting worker reports where its encode is.
var ProgressEvery = 5 * time.Second

// upload sends the file at name as part (index), going on from what the server has; it returns the
// file's SHA-256 and size.
func (c *Client) upload(ctx context.Context, l *Lease, name, part string, index int) (string, int64, error) {
	q := "?part=" + part + "&index=" + strconv.Itoa(index)
	for try := 0; ; try++ {
		res, err := c.request(ctx, http.MethodHead, "leases/"+l.ID+"/result"+q, nil, nil)
		if err != nil {
			return "", 0, err
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return "", 0, &APIError{Status: res.StatusCode, Code: "lease_gone", Message: res.Status}
		}
		off, _ := strconv.ParseInt(res.Header.Get("Upload-Offset"), 10, 64)
		f, err := os.Open(name)
		if err != nil {
			return "", 0, err
		}
		st, _ := f.Stat()
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			f.Close()
			return "", 0, err
		}
		res, err = c.request(ctx, http.MethodPut, "leases/"+l.ID+"/result"+q, f, map[string]string{"Upload-Offset": strconv.FormatInt(off, 10),
			"Content-Type": "application/octet-stream"})
		f.Close()
		if err == nil && res.StatusCode == http.StatusOK {
			res.Body.Close()
			sum, err := fileSum(name)
			return sum, st.Size(), err
		}
		if err == nil {
			err = apiErr(res)
			res.Body.Close()
			if leaseGone(err) {
				return "", 0, err
			}
		}
		if ctx.Err() != nil || try >= 5 {
			return "", 0, fmt.Errorf("uploading the new file: %w", err)
		}
		time.Sleep(time.Second)
	}
}

func fileSum(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// report tells the server how it went (on an upload it doesn't take, the file goes once more).
func (c *Client) report(ctx context.Context, l *Lease, body map[string]any) error {
	b, _ := json.Marshal(body)
	res, err := c.request(ctx, http.MethodPost, "leases/"+l.ID+"/report", bytes.NewReader(b), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return apiErr(res)
	}
	return nil
}

// gb is a size in GB, to one decimal.
func gb(n uint64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB" }

// hardwareStop is a conversion the Convert step's hardware choice stopped (only, or fail): its words are plain and
// the job is not retried. err is what ffmpeg said, for the job log.
type hardwareStop struct {
	words string
	err   error
}

func (e *hardwareStop) Error() string { return e.words }
func (e *hardwareStop) Unwrap() error { return e.err }
