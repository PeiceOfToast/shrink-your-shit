// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// removedServer refuses every call as the server does for a removed worker's token: 401 worker_removed with the
// server's sentence. It counts the hellos, so a test can see whether the worker asked again.
func removedServer(t *testing.T, hellos *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/hello") {
			atomic.AddInt32(hellos, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"worker_removed","message":"This worker was removed by the server."}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A worker the server removed is told once: Run ends with the server's sentence, its saved credential is deleted so it
// does not resume with a token the server refuses, and the hello is not asked again.
func TestARemovedWorkerIsToldOnceAndItsCredentialGoes(t *testing.T) {
	var hellos int32
	srv := removedServer(t, &hellos)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: srv.URL, Name: "Den PC", Token: "gone", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard,
		Answer: func() (hw.Answer, bool) { return hw.Answer{}, false }}

	err := c.Run(ctx)
	if !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("Run = %v; want ErrWorkerRemoved", err)
	}
	if !strings.Contains(err.Error(), "This worker was removed by the server.") ||
		!strings.Contains(err.Error(), "Its saved credential was deleted.") {
		t.Fatalf("Run's message = %q; want the server's sentence and that the credential was deleted", err)
	}
	if _, statErr := os.Stat(credentialPath(work)); !os.IsNotExist(statErr) {
		t.Fatalf("worker.json after the removal: %v; want it deleted", statErr)
	}
	if n := atomic.LoadInt32(&hellos); n != 1 {
		t.Fatalf("%d hellos; a removed worker must not ask again", n)
	}
}

// The same answer from a renew is the removal too, and it stops the job loop rather than retrying.
func TestARenewRefusedAsRemovedIsARemoval(t *testing.T) {
	var hellos int32
	srv := removedServer(t, &hellos)
	c := &Client{Address: srv.URL, Out: io.Discard}
	c.token = "gone"

	err := c.Renew(context.Background(), ClaimedJob{}, nil, nil)
	if !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("renew = %v; want ErrWorkerRemoved", err)
	}
	if !isRefusal(err) {
		t.Fatalf("a removal is not a refusal to stop on: %v", err)
	}
}
