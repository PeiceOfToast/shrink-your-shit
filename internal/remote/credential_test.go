// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The credential round-trips through the work folder, and the file is owner-only (a token is a password).
func TestCredentialRoundTripsAndIsOwnerOnly(t *testing.T) {
	work := t.TempDir()
	want := Credential{Server: "http://10.0.0.5:8484", WorkerID: "w1", Name: "Worker-001", Token: "tok", MachineID: "m1"}
	if err := SaveCredential(work, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := LoadCredential(work)
	if err != nil || !ok || got != want {
		t.Fatalf("loaded %+v, %v, %v; want %+v", got, ok, err, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(work, credentialName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("worker.json mode = %v, want 0600", info.Mode().Perm())
	}
}

// A machine with no saved credential that is started with no --join is told to join a server, and makes no request.
func TestResumeWithNoCredentialSaysToJoin(t *testing.T) {
	c := &Client{WorkDir: t.TempDir()}
	if err := c.Run(context.Background()); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("resume with nothing saved = %v, want ErrNotJoined", err)
	}
}
