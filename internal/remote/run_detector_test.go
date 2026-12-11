// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// Run returns only after the encoder detector it started has ended. The detector here has one pass in progress: its
// media calls are held until the test releases them, and they do not give way to the context, as a slow encode does.
// The release comes a little after Run starts waiting, so Run must not return before it.
func TestRunWaitsForItsDetectorBeforeItReturns(t *testing.T) {
	withTools(t)
	// The server refuses only once the pass is inside a held call. Refusing sooner can cancel the pass before its first
	// media call, and a pass that ends cleanly there proves nothing about Run waiting.
	entered := make(chan struct{})
	var enterOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"worker_token","message":"This worker was removed, or its token is no longer valid. Pair it again."}}`)
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	if err := SaveCredential(work, Credential{Server: srv.URL, Name: "Den PC", Token: "stale", MachineID: "m1"}); err != nil {
		t.Fatal(err)
	}

	held := make(chan struct{})
	var released atomic.Bool
	hold := func(ctx context.Context) error {
		enterOnce.Do(func() { close(entered) })
		<-held // a slow encode: it keeps going whatever the context says
		return errors.New("released")
	}
	mf := media.MediaFuncs{
		ProbeFunc: func(ctx context.Context, path string) (media.Info, error) { return media.Info{}, hold(ctx) },
		RunFunc: func(ctx context.Context, argv []string, onProgress func(media.Progress)) (media.Result, error) {
			return media.Result{}, hold(ctx)
		},
		CaptureFunc: func(ctx context.Context, argv []string) (media.Output, error) {
			return media.Output{}, hold(ctx)
		},
	}

	c := &Client{WorkDir: work, HeartbeatEvery: 5 * time.Millisecond, Out: io.Discard}
	c.detector = func(ctx context.Context, work string) *hw.Detector {
		dir := filepath.Join(work, "encoders")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil
		}
		d := hw.NewDetector(mf, dir, []hw.Candidate{{Encoder: "libx264", Family: encode.FamilyCPU, Codec: "h264"}}, nil)
		d.Start(ctx)
		return d
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		released.Store(true)
		close(held)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Run(ctx); err == nil {
		t.Fatal("a refused saved token ended the run with no error")
	}
	if ctx.Err() != nil {
		t.Fatal("Run did not return on its own: it was still running at the 10 s limit")
	}
	if !released.Load() {
		t.Fatal("Run returned while its encoder detector pass was still running")
	}
}
