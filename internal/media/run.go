// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package media

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrFFmpegMissing means the program Run was asked to start is not on PATH.
var ErrFFmpegMissing = errors.New("ffmpeg not found")

// Result is how one run ended: the exit code, how long it took, the end of its stderr (the job
// card's key lines come from these later) and the process id.
type Result struct {
	ExitCode int
	Duration time.Duration
	KeyLines []string
	PID      int
}

// Progress is one ffmpeg progress block. OutTime and TotalSize are both here on every tick,
// because the worker's stall watch (L-Q-6, L-SAFE-14) counts output growth as progress too.
type Progress struct {
	OutTime   time.Duration
	TotalSize int64
	Frame     int64
	FPS       float64
	Speed     float64
}

// keyLineCount is how much of ffmpeg's stderr a Result keeps.
const keyLineCount = 50

// Run starts argv (the program first, then its arguments) with ffmpeg's progress on a pipe and
// calls onProgress once per block. On context cancellation the whole process tree is killed
// (L-Q-7): on Unix the command runs in its own process group, on Windows in a job object.
//
// Run owns the progress flags: it appends "-progress pipe:1 -nostats" itself, so callers build
// the encode command without them.
func Run(ctx context.Context, argv []string, onProgress func(Progress)) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("run: no program given")
	}
	program := argv[0]
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("run %s: %w", program, err)
	}
	bin := tool(program)
	if _, err := exec.LookPath(bin); err != nil {
		return Result{}, fmt.Errorf("run %s: %w: %v", program, ErrFFmpegMissing, err)
	}

	args := append([]string(nil), argv[1:]...)
	args = append(args, "-progress", "pipe:1", "-nostats")
	// Run stops its own process group on cancel (below), so the command is not tied to ctx here.
	cmd := toolCommand(context.Background(), program, args...)
	// The pipes are ours rather than StdoutPipe/StderrPipe, because Wait closes the read ends of
	// those while a reader may still be using them, and a reader beside Wait is what lets a
	// leftover child holding the pipe be handled at all.
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		return Result{}, fmt.Errorf("run %s: make a progress pipe: %w", program, err)
	}
	stderr, stderrW, err := os.Pipe()
	if err != nil {
		stdout.Close()
		stdoutW.Close()
		return Result{}, fmt.Errorf("run %s: make an error pipe: %w", program, err)
	}
	// The read ends are ours, so closing them is ours too: waitRead closes one early only when a
	// reader is still stuck past the grace, and the defer is what keeps the normal EOF path from
	// leaking two descriptors per run until a finalizer happens to collect them.
	defer stdout.Close()
	defer stderr.Close()
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	key := &lineRing{max: keyLineCount}

	res := Result{}
	started := time.Now()
	tree, err := startTree(cmd)
	if err != nil {
		stdoutW.Close()
		stderrW.Close()
		return res, fmt.Errorf("run %s: %w", program, err)
	}
	res.PID = cmd.Process.Pid
	// The child inherited its own copies; ours would keep the pipes from ever reaching EOF.
	stdoutW.Close()
	stderrW.Close()

	// The watcher is the only thing that kills the tree on cancel. Waiting for it to return before
	// release() means the two never touch the handles at the same time: if ctx fires just as the
	// process ends, release could otherwise close a handle kill is still using.
	finished := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			tree.kill()
		case <-finished:
		}
	}()

	// Reading both pipes runs beside Wait, so a child that outlives the program cannot hold us in a
	// read: after Wait we kill the tree and close our ends.
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		readProgress(stdout, onProgress)
	}()
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(key, stderr)
	}()
	waitErr := cmd.Wait()
	// Anything still holding a pipe after the program exited is a leftover child.
	tree.kill()
	// The readers finish by themselves once the tree is gone; closing our end is only the guard for
	// something outside the tree still holding the pipe, and the grace keeps a close from throwing
	// away tail data the reader had not drained yet.
	waitRead(progressDone, stdout.Close)
	waitRead(stderrDone, stderr.Close)
	close(finished)
	<-watcherDone
	tree.release()

	res.Duration = time.Since(started)
	res.KeyLines = key.Lines()
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	} else {
		res.ExitCode = -1
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, fmt.Errorf("run %s: %w", program, ctxErr)
	}
	if waitErr != nil {
		line := ""
		if lines := res.KeyLines; len(lines) > 0 {
			line = ": " + lines[len(lines)-1]
		}
		return res, fmt.Errorf("run %s: ffmpeg exited with code %d%s", program, res.ExitCode, line)
	}
	return res, nil
}

// readGrace is how long a pipe reader may take to see EOF once the tree is gone before we close the
// pipe under it. Anything this slow is holding a process outside the tree.
const readGrace = time.Second

// waitRead waits for a reader to finish, and closes its pipe to unblock it after the grace.
func waitRead(done <-chan struct{}, closePipe func() error) {
	select {
	case <-done:
	case <-time.After(readGrace):
		closePipe()
		<-done
	}
}

// readProgress parses ffmpeg's -progress stream and calls onProgress at the end of each block,
// when every field of the block has been read. It returns the last block seen.
func readProgress(r io.Reader, onProgress func(Progress)) Progress {
	var block, last Progress
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch key {
		case "out_time_us":
			if us, err := strconv.ParseInt(value, 10, 64); err == nil && us >= 0 {
				block.OutTime = time.Duration(us) * time.Microsecond
			}
		case "out_time":
			// Kept as a fallback for builds that omit out_time_us.
			if block.OutTime == 0 {
				if d, ok := parseClock(value); ok {
					block.OutTime = d
				}
			}
		case "total_size":
			block.TotalSize = parseCount(value)
		case "frame":
			block.Frame = parseCount(value)
		case "fps":
			block.FPS = parseNumber(value)
		case "speed":
			block.Speed = parseNumber(strings.TrimSuffix(value, "x"))
		case "progress":
			// "continue" or "end" ends the block; emit it whole and start the next one empty, so a
			// field the next block omits does not repeat this one's value.
			last = block
			if onProgress != nil {
				onProgress(block)
			}
			block = Progress{}
		}
	}
	if err := sc.Err(); err != nil {
		// A line over the buffer ends the scan. Keep draining so the child is never blocked
		// writing progress we stopped reading.
		_, _ = io.Copy(io.Discard, r)
	}
	return last
}

// parseClock reads ffmpeg's "HH:MM:SS.ffffff".
func parseClock(value string) (time.Duration, bool) {
	hourText, rest, ok := strings.Cut(value, ":")
	if !ok {
		return 0, false
	}
	minuteText, secondText, ok := strings.Cut(rest, ":")
	if !ok {
		return 0, false
	}
	hour, err1 := strconv.Atoi(hourText)
	minute, err2 := strconv.Atoi(minuteText)
	second, err3 := strconv.ParseFloat(secondText, 64)
	if err1 != nil || err2 != nil || err3 != nil || hour < 0 || minute < 0 || second < 0 {
		return 0, false
	}
	return time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute +
		time.Duration(second*float64(time.Second)), true
}

// parseCount reads a whole number, and 0 for ffmpeg's "N/A".
func parseCount(value string) int64 {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// parseNumber reads a decimal number, and 0 for ffmpeg's "N/A".
func parseNumber(value string) float64 {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// lineRing keeps the last max non-empty stderr lines. It is written by the child's stderr pipe
// and read after Wait, so it needs a lock. A write may end mid-line, so the tail of one write is
// held until the rest of the line arrives.
type lineRing struct {
	max     int
	mu      sync.Mutex
	partial string
	ring    []string
}

func (l *lineRing) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := strings.Split(l.partial+string(p), "\n")
	l.partial = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		l.push(line)
	}
	return len(p), nil
}

// Lines is the ring; any partial last line that never got its newline is included once.
func (l *lineRing) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]string(nil), l.ring...)
	if line := strings.TrimSpace(l.partial); line != "" {
		out = append(out, line)
		if len(out) > l.max {
			out = out[len(out)-l.max:]
		}
	}
	return out
}

func (l *lineRing) push(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	l.ring = append(l.ring, line)
	if len(l.ring) > l.max {
		l.ring = l.ring[len(l.ring)-l.max:]
	}
}

// toolDir, when set, is the folder with the ffmpeg and ffprobe the installer put in place. PATH is the fallback.
var toolDir string

// SetToolDir makes media use <dir>/ffmpeg and <dir>/ffprobe. An empty dir keeps the PATH lookup.
func SetToolDir(dir string) { toolDir = dir }

// InstallToolDir is where the installer puts ffmpeg and ffprobe (deploy/install.sh). A worker started by hand, or by a
// unit that sets no SYP_FFMPEG_DIR, still finds them there.
const InstallToolDir = "/opt/syp/ffmpeg"

// installToolDir is a variable so a test can stand in for the install location on a machine that has none.
var installToolDir = InstallToolDir

// ResolveToolDir is the folder to take ffmpeg and ffprobe from: the folder given, else $SYP_FFMPEG_DIR, else the
// install location when it holds both, else "" for the PATH lookup. The server and `syp worker` both call it, so the
// two find the tools the same way.
func ResolveToolDir(dir string) string {
	if dir == "" {
		dir = os.Getenv("SYP_FFMPEG_DIR")
	}
	if dir != "" {
		return dir
	}
	if HasTools(installToolDir) {
		return installToolDir
	}
	return ""
}

// HasTools is whether dir holds both ffmpeg and ffprobe, found the way a run would find them.
func HasTools(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// MissingTool is the first of ffmpeg and ffprobe a run could not start, or "" when both are there. It looks through
// tool(), so the tool folder is where it looks, exactly as the runs do.
func MissingTool() string {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool(name)); err != nil {
			return name
		}
	}
	return ""
}

// tool is the program to run for name. Only ffmpeg and ffprobe come from toolDir; anything else is left to PATH.
func tool(name string) string {
	if toolDir == "" || (name != "ffmpeg" && name != "ffprobe") {
		return name
	}
	return filepath.Join(toolDir, name)
}

// toolCommand is how every ffmpeg and ffprobe child is made: the program comes from the tool folder and its environment
// is toolEnv's. Nothing in this package starts one of those tools any other way, so a new caller cannot leave the
// installer's library folder out (review2 #852 F1, F2).
func toolCommand(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tool(program), args...)
	cmd.Env = toolEnv(program)
	return cmd
}

// ToolVersion is what ffmpeg or ffprobe says it is: the version word on the first line of -version output, found
// through tool(), so the installer's folder is where it looks. The health check asks this to say what is installed.
func ToolVersion(ctx context.Context, name string) (string, error) {
	if name != "ffmpeg" && name != "ffprobe" {
		return "", fmt.Errorf("tool version: %q is not ffmpeg or ffprobe", name)
	}
	if _, err := exec.LookPath(tool(name)); err != nil {
		return "", errors.New(name + " not found")
	}
	out, err := toolCommand(ctx, name, "-version").Output()
	if err != nil {
		return "", fmt.Errorf("%s did not answer: %w", name, err)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	if version, ok := versionOf(name, line); ok {
		return version, nil
	}
	return "", errors.New(name + " did not say its version")
}

// versionOf reads the version word from a tool's first -version line: "ffmpeg version 7.0.2 Copyright …".
func versionOf(name, line string) (string, bool) {
	fields := strings.Fields(line)
	if len(fields) >= 3 && fields[0] == name && fields[1] == "version" {
		return fields[2], true
	}
	return "", false
}

// toolEnv is the environment of one ffmpeg or ffprobe process. When the tool folder has a lib folder (the installer's
// libva 2.22, S3-1c), that folder goes first on LD_LIBRARY_PATH for this process only: the service keeps its own
// environment, and LIBVA_DRIVERS_PATH stays the system's, so the system's Mesa and Intel drivers still load. nil means
// the process inherits the environment as it is.
func toolEnv(name string) []string {
	if toolDir == "" || (name != "ffmpeg" && name != "ffprobe") {
		return nil
	}
	lib := filepath.Join(toolDir, "lib")
	if fi, err := os.Stat(lib); err != nil || !fi.IsDir() {
		return nil
	}
	value := lib
	if prev := os.Getenv("LD_LIBRARY_PATH"); prev != "" {
		value += ":" + prev
	}
	return append(os.Environ(), "LD_LIBRARY_PATH="+value)
}
