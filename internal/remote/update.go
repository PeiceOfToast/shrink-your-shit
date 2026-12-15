// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// UpdateState is a worker's self-update state, as its hello reports it: waiting (a build is due, and the job it is
// running finishes first), updating, or failed with why. A hello without one clears what the server kept.
type UpdateState struct {
	State string  `json:"state"`
	To    string  `json:"to"`
	Error *string `json:"error,omitempty"`
	At    string  `json:"at"`
}

// errRestarted says a worker took the server's build through the version gate and is being replaced: the process
// does not get here when the replacement works, so this is only seen when the restart stub returns.
var errRestarted = errors.New("restarting into the server's build")

// updateRetry is how long a worker waits after a failed update before it tries the same server version again.
const updateRetry = time.Hour

// updateDue says whether a worker on local should move to the server's build. A dev build on either side never does.
func updateDue(local, server string) bool {
	return server != "" && local != server && local != "dev" && server != "dev"
}

// noteServerVersion takes the server's version from a hello answer: an update becomes due when the versions differ, and
// the state the worker reports says waiting until the update runs.
func (c *Client) noteServerVersion(server string) {
	c.updMu.Lock()
	defer c.updMu.Unlock()
	if !updateDue(c.Version, server) {
		c.upd, c.wanted = nil, ""
		return
	}
	if c.failedTo == server && time.Now().Sub(c.failedAt) < updateRetry {
		return
	}
	if c.wanted == server {
		return
	}
	c.wanted = server
	c.upd = &UpdateState{State: "waiting", To: server, At: time.Now().UTC().Format(time.RFC3339)}
}

// wantedUpdate is the server version this worker should move to, or "" when none is due.
func (c *Client) wantedUpdate() string {
	c.updMu.Lock()
	defer c.updMu.Unlock()
	return c.wanted
}

// updateReport is the state a hello carries: nil when there is nothing to report.
func (c *Client) updateReport() *UpdateState {
	c.updMu.Lock()
	defer c.updMu.Unlock()
	if c.upd == nil {
		return nil
	}
	cp := *c.upd
	return &cp
}

// setUpdate records a state change for the next hello.
func (c *Client) setUpdate(state, to string, failure error) {
	c.updMu.Lock()
	defer c.updMu.Unlock()
	u := &UpdateState{State: state, To: to, At: time.Now().UTC().Format(time.RFC3339)}
	if failure != nil {
		msg := failure.Error()
		u.Error = &msg
		c.failedTo, c.failedAt = to, time.Now()
		c.wanted = ""
	}
	c.upd = u
}

// applyUpdate runs the update the server asked for. It is called only between jobs (the work loop has finished the one
// it ran), so the update drains first. On success it re-execs the new build, which does not return; a failure keeps
// the old build, says why, and returns the error so the loop goes back to work.
func (c *Client) applyUpdate(ctx context.Context, base, token, to string) error {
	c.setUpdate("updating", to, nil)
	err := c.swapBuild(ctx, base, token)
	if err != nil {
		c.setUpdate("failed", to, err)
		return err
	}
	// Only a test gets here: the restart stub returned. The update is done, so nothing is wanted any more.
	c.updMu.Lock()
	c.wanted, c.upd = "", nil
	c.updMu.Unlock()
	return nil
}

// swapBuild downloads the server's build for this os and arch, checks its sha256, and renames it over this program's
// executable. Only a regular file is swapped, and only on Linux.
func (c *Client) swapBuild(ctx context.Context, base, token string) error {
	if runtime.GOOS != "linux" {
		return errors.New("Update this worker by hand.")
	}
	exe, err := c.exeToSwap()
	if err != nil {
		return err
	}
	tmp, version, err := c.fetchBuild(ctx, base, token, exe)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not put the new build in place of %s: %w", exe, err)
	}
	return c.restart(exe, version)
}

// maxBuildBytes is the largest build a worker takes; buildIdle is how long a download may go without a byte before it
// is given up. Both are vars so a test can use small ones.
var (
	maxBuildBytes int64 = 512 << 20
	buildIdle           = 60 * time.Second
)

// buildHTTP is the client a build download uses. It has no total time limit: a build is tens of megabytes, and a slow
// link is still a link. The connection is bounded by its own waits (the dial and the response headers), and the body
// by buildIdle, which fetchBuild enforces.
func (c *Client) buildHTTP() *http.Client {
	base := c.http()
	tr := base.Transport
	if tr == nil {
		tr = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			// A download is one request: a connection kept alive here would stay open after the transport is dropped.
			DisableKeepAlives: true,
		}
	}
	return &http.Client{Transport: tr, CheckRedirect: base.CheckRedirect, Jar: base.Jar}
}

// idleReader reads a body and pushes its idle timer back on every byte, so a download that keeps moving is never cut.
type idleReader struct {
	r    io.Reader
	idle *time.Timer
	d    time.Duration
}

func (b *idleReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.idle.Reset(b.d)
	}
	return n, err
}

// fetchBuild downloads the build to a temp file in the folder of exe and checks its sha256 against the one the server
// sent. It returns the temp file's path and the version the server named. A build of this worker's own version, or one
// that is too large, has no length, or stops short, is refused before a byte is written. A failure removes the temp file.
func (c *Client) fetchBuild(ctx context.Context, base, token, exe string) (tmp, version string, err error) {
	q := url.Values{"os": {runtime.GOOS}, "arch": {runtime.GOARCH}}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/worker/v2/binary?"+q.Encode(), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	dl := c.buildHTTP()
	// Idle connections the download left behind are closed, also when the worker's own transport was used.
	defer dl.CloseIdleConnections()
	res, err := dl.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("download the new build: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var we wireError
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&we) == nil && we.Error.Message != "" {
			return "", "", errors.New(we.Error.Message)
		}
		return "", "", fmt.Errorf("download the new build: the server answered %d", res.StatusCode)
	}
	want := res.Header.Get("X-SYP-Sha256")
	version = res.Header.Get("X-SYP-Version")
	if want == "" || version == "" {
		return "", "", errors.New("the server's build came without its checksum or version")
	}
	if version == c.Version {
		return "", "", errors.New("the server's build is the same version as this one")
	}
	if res.ContentLength < 0 || res.ContentLength > maxBuildBytes {
		return "", "", fmt.Errorf("the server's build is not a size a worker takes (%d bytes; at most %d, with its length sent)", res.ContentLength, maxBuildBytes)
	}
	idle := time.AfterFunc(buildIdle, cancel)
	defer idle.Stop()
	body := &idleReader{r: res.Body, idle: idle, d: buildIdle}
	dir := filepath.Dir(exe)
	f, err := os.CreateTemp(dir, ".syp-update-*")
	if err != nil {
		return "", "", fmt.Errorf("the new build could not be written in %s: %w", dir, err)
	}
	tmp = f.Name()
	fail := func(e error) (string, string, error) {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", "", e
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxBuildBytes+1))
	if err != nil {
		return fail(fmt.Errorf("download the new build: %w", err))
	}
	if n != res.ContentLength {
		return fail(fmt.Errorf("download the new build: it stopped at %d of %d bytes", n, res.ContentLength))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fail(errors.New("the new build's checksum does not match the server's, so it was not used"))
	}
	if err := f.Chmod(0o755); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	return tmp, version, nil
}

// sweepBuildTemps removes the temp files an update left beside the executable when it was stopped part way: at start
// no update is running, so any .syp-update-* file in that folder is stale.
func (c *Client) sweepBuildTemps() {
	exe, err := c.exePath()
	if err != nil {
		return
	}
	dir := filepath.Dir(exe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".syp-update-") {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// restart re-execs this program with the same arguments, so the new build takes over the process. It does not return
// on success; a test replaces it.
func (c *Client) restart(exe, version string) error {
	fmt.Fprintf(c.out(), "update: moving to %s\n", version)
	if c.reexec == nil {
		return reexecSelf(exe, os.Args)
	}
	return c.reexec(exe, os.Args)
}

// updateFromGate tries the update for a worker the version gate refused. The gate sends no hello answer, so the
// version comes from the build route's header. It returns nil only when the process is being replaced (in tests, when
// the restart stub returns); any error means the refusal stands.
func (c *Client) updateFromGate(ctx context.Context, base, token string) error {
	if runtime.GOOS != "linux" {
		return errors.New("Update this worker by hand.")
	}
	exe, err := c.exeToSwap()
	if err != nil {
		return err
	}
	tmp, version, err := c.fetchBuild(ctx, base, token, exe)
	if err != nil {
		return err
	}
	if !updateDue(c.Version, version) {
		_ = os.Remove(tmp)
		return errors.New("the server's build is the same version as this one")
	}
	// The heartbeat can get here while a job runs: the swap and the re-exec wait for it to finish.
	select {
	case c.jobSlot() <- struct{}{}:
	case <-ctx.Done():
		_ = os.Remove(tmp)
		return ctx.Err()
	}
	defer func() { <-c.jobSlot() }()
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not put the new build in place of %s: %w", exe, err)
	}
	return c.restart(exe, version)
}

// jobSlot is the job slot (see Client.jobSem), made on first use.
func (c *Client) jobSlot() chan struct{} {
	c.jobOnce.Do(func() { c.jobSem = make(chan struct{}, 1) })
	return c.jobSem
}

// exeToSwap is the executable an update replaces, or the reason it cannot be replaced. Both update paths check it
// before they download anything: only a regular file is swapped, so a directory, a fifo or a link is refused and
// nothing is written beside it.
func (c *Client) exeToSwap() (string, error) {
	exe, err := c.exePath()
	if err != nil {
		return "", fmt.Errorf("find this program: %w", err)
	}
	info, err := os.Lstat(exe)
	if err != nil {
		return "", fmt.Errorf("find this program: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file, so it is not swapped. Update this worker by hand.", exe)
	}
	return exe, nil
}

// exePath is this program's own executable, resolved through symlinks. A test replaces it.
func (c *Client) exePath() (string, error) {
	if c.exe != nil {
		return c.exe()
	}
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}
