// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package installtest runs deploy/install.sh with stub commands, so `go test ./...` checks what it does before it
// changes anything.
package installtest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const archMessage = "Shrink Your Shit needs a 64-bit x86 (amd64) system"

// changers are the commands that could change the machine. Each is a stub that only logs its name.
var changers = []string{"mkdir", "mktemp", "install", "cp", "mv", "rm", "chown", "chmod", "ln", "useradd", "groupadd",
	"systemctl", "apt-get", "curl", "wget", "tar", "id"}

// result is one run of the installer: its exit code, its output and what the stubs logged.
type result struct {
	code   int
	out    string
	logged string
}

// script is deploy/install.sh's bytes.
func script(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// run runs sh with args, and stdin as its input when it is not nil, on a PATH that holds only a fake uname printing
// machine and the logging stubs. id is not root (1000), so a run that gets past the processor stops at the root check.
func run(t *testing.T, machine string, stdin []byte, args ...string) result {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is a Linux shell script")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "changes.log")
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!"+sh+"\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("uname", "printf '%s\\n' '"+machine+"'\n")
	for _, name := range changers {
		body := "printf '%s\\n' '" + name + "' >> '" + log + "'\n"
		if name == "id" {
			body += "printf '1000\\n'\n"
		}
		write(name, body)
	}
	cmd := exec.Command(sh, args...)
	cmd.Env = []string{"PATH=" + bin, "HOME=" + dir, "LC_ALL=C"}
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run sh: %v", err)
	}
	logged, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return result{code, string(out), string(logged)}
}

// runFile runs install.sh as a file with args.
func runFile(t *testing.T, machine string, args ...string) result {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return run(t, machine, nil, append([]string{path}, args...)...)
}

// On an arm64 machine the installer stops with the amd64 message before it runs anything that could change the
// machine, for a server and for a worker alike.
func TestInstallRefusesAnArm64MachineBeforeChangingAnything(t *testing.T) {
	for _, args := range [][]string{nil, {"--worker", "192.168.1.10:8484"}, {"--join", "192.168.1.10:8484"}} {
		r := runFile(t, "aarch64", args...)
		if r.code != 1 {
			t.Errorf("args %q: exit %d; want 1 (output %q)", args, r.code, r.out)
		}
		if !strings.Contains(r.out, archMessage) {
			t.Errorf("args %q: output %q; want %q", args, r.out, archMessage)
		}
		if r.logged != "" {
			t.Errorf("args %q: these ran before the refusal: %q; want none", args, r.logged)
		}
	}
}

// The positive control: on x86_64 the processor check passes, so the arch message is absent and the script goes on
// to the root check (the id stub ran).
func TestInstallAcceptsAnX8664Machine(t *testing.T) {
	r := runFile(t, "x86_64")
	if strings.Contains(r.out, archMessage) {
		t.Fatalf("x86_64 got the processor refusal: exit %d, %q", r.code, r.out)
	}
	if r.logged != "id\n" {
		t.Errorf("the stub log is %q; want only id, from the root check after the processor check (output %q)", r.logged, r.out)
	}
}

const cutOff = "the installer download was cut off; nothing was changed. Run the line again."

// A download cut off anywhere runs nothing: the script is one function, called on its last line with a marker after
// the arguments. Each cut is piped to sh, as `wget ... | sh` would, on an x86_64 machine, so a cut that got past the
// marker would reach the id stub.
func TestATruncatedInstallerRunsNothing(t *testing.T) {
	full := script(t)
	const lastLine = "\nmain \"$@\" --end-of-installer\n"
	if !bytes.HasSuffix(full, []byte(lastLine)) {
		t.Fatalf("install.sh does not end with the line %q", lastLine[1:])
	}
	last := len(full) - len(lastLine) + 1 // where the last line starts
	cuts := map[string]int{
		"right before the last line":   last,
		"inside the last line's quote": last + len(`main "$`),
		"inside the processor check":   bytes.Index(full, []byte("x86_64|amd64)")) + 3,
		"inside the root check":        bytes.Index(full, []byte(`if [ "$(id -u)" -ne 0 ]`)) + 10,
	}
	for i := 1; i <= 8; i++ {
		cuts["at "+string(rune('0'+i))+"/9 of the file"] = len(full) * i / 9
	}
	for name, at := range cuts {
		r := run(t, "x86_64", full[:at])
		if r.logged != "" || strings.Contains(r.out, "install:") {
			t.Errorf("cut %s (byte %d of %d): exit %d, stubs ran %q, output %q; want nothing run", name, at, len(full), r.code, r.logged, r.out)
		}
	}
	// Cuts that leave a whole call of main, without the whole marker: main runs, and refuses before anything else, for
	// a server line and for a --join line alike.
	for _, cut := range []string{`main`, `main "$@"`, `main "$@" --end-of-inst`} {
		for _, args := range [][]string{nil, {"-s", "--", "--join", "h:1"}} {
			r := run(t, "x86_64", full[:last+len(cut)], args...)
			if r.code != 1 || r.logged != "" || !strings.Contains(r.out, cutOff) {
				t.Errorf("cut after %q, args %q: exit %d, stubs ran %q, output %q; want exit 1 with %q and nothing run", cut, args, r.code, r.logged, r.out, cutOff)
			}
		}
	}
	// The control: the whole script, piped the same way, does run (it stops at the root check), and --join arrives
	// intact through sh -s.
	if r := run(t, "x86_64", full); r.logged != "id\n" {
		t.Errorf("the whole script piped to sh: stubs ran %q, output %q; want id from the root check", r.logged, r.out)
	}
	if r := run(t, "x86_64", full, "-s", "--", "--join", "h:1"); r.logged != "id\n" || !strings.Contains(r.out, "| sudo sh -s -- --join h:1\n") {
		t.Errorf("the whole script with --join h:1: stubs ran %q, output %q; want the root check's --join h:1 hint", r.logged, r.out)
	}
}

// `sh -s -- --join host:port` reaches main's arguments, and the processor check still comes first.
func TestJoinThroughStdinRefusesArm64First(t *testing.T) {
	r := run(t, "aarch64", script(t), "-s", "--", "--join", "host:1234")
	if r.code != 1 || !strings.Contains(r.out, archMessage) || r.logged != "" {
		t.Fatalf("exit %d, output %q, stubs ran %q; want exit 1 with %q and nothing run", r.code, r.out, r.logged, archMessage)
	}
}

// --worker is --join: through stdin, both stop at the root check with the same --join hint, and only id ran.
func TestWorkerIsTheSameOptionAsJoin(t *testing.T) {
	join := run(t, "x86_64", script(t), "-s", "--", "--join", "host:1234")
	worker := run(t, "x86_64", script(t), "-s", "--", "--worker", "host:1234")
	for name, r := range map[string]result{"--join": join, "--worker": worker} {
		if r.code != 1 || r.logged != "id\n" || !strings.Contains(r.out, "wget -nv -O- ") || !strings.Contains(r.out, "| sudo sh -s -- --join host:1234") {
			t.Errorf("%s: exit %d, stubs ran %q, output %q; want exit 1 at the root check with the --join hint", name, r.code, r.logged, r.out)
		}
	}
	if join.out != worker.out {
		t.Errorf("--join says %q but --worker says %q; want the same", join.out, worker.out)
	}
}

// An empty download piped to sh runs nothing. sh exits 0 on empty input, so the visible error for a failed download is
// wget's or curl's own (wget -nv and curl -fsS print it), not the installer's.
func TestAnEmptyScriptRunsNothing(t *testing.T) {
	for _, args := range [][]string{nil, {"-s", "--", "--join", "h:1"}} {
		r := run(t, "x86_64", []byte{}, args...)
		if r.logged != "" || r.out != "" {
			t.Errorf("args %q: an empty script ran %q and printed %q (exit %d); want nothing", args, r.logged, r.out, r.code)
		}
	}
}
