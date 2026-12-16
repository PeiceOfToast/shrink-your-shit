// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package installtest runs deploy/install.sh with stub commands, so `go test ./...` checks what it does before it
// changes anything.
package installtest

import (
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

// runInstall runs install.sh with args, on a PATH that holds only a fake uname printing machine and the logging stubs.
// It returns the exit code, the output and what the stubs logged.
func runInstall(t *testing.T, machine string, args ...string) (int, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is a Linux shell script")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	script, err := filepath.Abs(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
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
			body += "printf '1000\\n'\n" // not root, so a run that gets past the processor stops at the root check
		}
		write(name, body)
	}
	cmd := exec.Command(sh, append([]string{script}, args...)...)
	cmd.Env = []string{"PATH=" + bin, "HOME=" + dir, "LC_ALL=C"}
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run install.sh: %v", err)
	}
	logged, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out), string(logged)
}

// On an arm64 machine the installer stops with the amd64 message before it runs anything that could change the
// machine, for a server and for a worker alike.
func TestInstallRefusesAnArm64MachineBeforeChangingAnything(t *testing.T) {
	for _, args := range [][]string{nil, {"--worker", "192.168.1.10:8484"}} {
		code, out, logged := runInstall(t, "aarch64", args...)
		if code != 1 {
			t.Errorf("args %q: exit %d; want 1 (output %q)", args, code, out)
		}
		if !strings.Contains(out, archMessage) {
			t.Errorf("args %q: output %q; want %q", args, out, archMessage)
		}
		if logged != "" {
			t.Errorf("args %q: these ran before the refusal: %q; want none", args, logged)
		}
	}
}

// The positive control: on x86_64 the processor check passes, so the arch message is absent and the script goes on
// to the root check (the id stub ran).
func TestInstallAcceptsAnX8664Machine(t *testing.T) {
	code, out, logged := runInstall(t, "x86_64")
	if strings.Contains(out, archMessage) {
		t.Fatalf("x86_64 got the processor refusal: exit %d, %q", code, out)
	}
	if !strings.Contains(logged, "id\n") {
		t.Errorf("the stub log is %q; want id, from the root check after the processor check (output %q)", logged, out)
	}
}
