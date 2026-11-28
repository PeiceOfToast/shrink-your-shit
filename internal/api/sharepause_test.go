// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
)

// addShareWithLibrary makes a share on the fake helper and a library on its point, waits for the
// share to drop on that library, and answers both.
func (e *env) addShareWithLibrary(t *testing.T, address string) (share.Share, library.Library) {
	t.Helper()
	ctx := context.Background()
	sh, _, err := e.shares.Create(ctx, share.Input{Address: address, Username: "viewer", Password: "pw-1234-5678"})
	if err != nil {
		t.Fatalf("create the share %s: %v", address, err)
	}
	if !sh.Connected || sh.Point == "" {
		t.Fatalf("share %s = %+v, want a connected share with a point", address, sh)
	}
	lib, err := e.catalog.AddLibrary(ctx, library.NewLibrary{Path: sh.Point, ShareID: &sh.ID})
	if err != nil {
		t.Fatalf("add a library on %s: %v", sh.Point, err)
	}
	if _, err := e.catalog.MarkShareDown(ctx, lib.ID); err != nil {
		t.Fatalf("pause the library for the share: %v", err)
	}
	return sh, lib
}

// sharePaused reads the library's share pause as the catalog has it.
func (e *env) sharePaused(t *testing.T, id int64) library.Library {
	t.Helper()
	lib, err := e.catalog.GetLibrary(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// TestReconnectClearsOnlyTheSharePause is the wrong-share refusal through the page's Try again: a
// reconnect of one share resumes that share's libraries, scans them again, and leaves another
// share's waiting library exactly as it was (S3-7 §4).
func TestReconnectClearsOnlyTheSharePause(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.shareDown = func(context.Context, string) bool { return false }
	e.ready()

	first, firstLib := e.addShareWithLibrary(t, "//nas/first")
	_, secondLib := e.addShareWithLibrary(t, "//nas/second")
	secondDownAt := e.sharePaused(t, secondLib.ID).ShareDownAt
	if secondDownAt == nil {
		t.Fatal("the second library has no drop time")
	}

	rec := e.do(http.MethodPost, "/api/v2/shares/"+strconv.FormatInt(first.ID, 10)+"/reconnect",
		"", write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconnect: %d %s", rec.Code, rec.Body)
	}
	if got := e.nextScan(); got.ID != firstLib.ID {
		t.Fatalf("scanned library %d, want the resumed %d", got.ID, firstLib.ID)
	}
	select {
	case lib := <-e.scans.done:
		t.Fatalf("a second scan started for library %d; only the named share's libraries resume", lib.ID)
	default:
	}

	if got := e.sharePaused(t, firstLib.ID); got.SharePaused || got.ShareDownAt != nil {
		t.Errorf("the resumed library = %+v, want its share pause cleared", got)
	}
	still := e.sharePaused(t, secondLib.ID)
	if !still.SharePaused || still.ShareDownAt == nil || !still.ShareDownAt.Equal(*secondDownAt) {
		t.Errorf("the other share's library = %+v, want its pause and drop time kept", still)
	}
}

// TestReconnectKeepsThePauseWhenThePointDoesNotAnswer: the helper can say it mounted, but the point
// itself must answer before a pause is cleared.
func TestReconnectKeepsThePauseWhenThePointDoesNotAnswer(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.shareDown = func(context.Context, string) bool { return true }
	e.ready()
	sh, lib := e.addShareWithLibrary(t, "//nas/media")

	rec := e.do(http.MethodPost, "/api/v2/shares/"+strconv.FormatInt(sh.ID, 10)+"/reconnect",
		"", write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconnect: %d %s", rec.Code, rec.Body)
	}
	select {
	case got := <-e.scans.done:
		t.Fatalf("library %d was scanned, but its point does not answer", got.ID)
	default:
	}
	if got := e.sharePaused(t, lib.ID); !got.SharePaused || got.ShareDownAt == nil {
		t.Errorf("library = %+v, want the pause kept while the point does not answer", got)
	}
}

// TestResumeSharesLoopResumesWithoutThePerson: when the share answers again, the app's own look
// clears the pause and scans the library, so nobody has to press Try again (S3-7 §5).
func TestResumeSharesLoopResumesWithoutThePerson(t *testing.T) {
	e := newEnv(t, true)
	e.shareDown = func(context.Context, string) bool { return false }
	e.ready()
	sh, lib := e.addShareWithLibrary(t, "//nas/media")

	saved := shareResumeEvery
	shareResumeEvery = 5 * time.Millisecond
	t.Cleanup(func() { shareResumeEvery = saved })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.srv.ResumeSharesLoop(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("the resume loop did not stop with its context")
		}
	})

	if got := e.nextScan(); got.ID != lib.ID {
		t.Fatalf("scanned library %d, want the resumed %d", got.ID, lib.ID)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := e.sharePaused(t, lib.ID); !got.SharePaused && got.ShareDownAt == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("library %d is still paused for its share", lib.ID)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if calls := e.mounter.mountCalls(); len(calls) < 2 {
		t.Errorf("the helper was asked to mount %d times, want a mount attempt before the point was asked", len(calls))
	}
	_ = sh
}

// TestResumeSharesLoopHoldsForARefusedFolder: the share answers, but the library's folder is not the
// folder inside the mount any more (here it is gone, as a swapped link would be). The loop leaves the
// pause the job set for the next look: resuming would clear it and let the queue claim the library's
// jobs, which would only be requeued (risk 1).
func TestResumeSharesLoopHoldsForARefusedFolder(t *testing.T) {
	e := newEnv(t, true)
	e.shareDown = func(context.Context, string) bool { return false }
	e.ready()
	ctx := context.Background()
	sh, _, err := e.shares.Create(ctx, share.Input{Address: "//nas/media", Username: "viewer", Password: "pw-1234-5678"})
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(sh.Point, "first")
	second := filepath.Join(sh.Point, "second")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := e.catalog.AddLibrary(ctx, library.NewLibrary{Path: first, ShareID: &sh.ID})
	if err != nil {
		t.Fatal(err)
	}
	refusedLib, err := e.catalog.AddLibrary(ctx, library.NewLibrary{Path: second, ShareID: &sh.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{lib.ID, refusedLib.ID} {
		if _, err := e.catalog.MarkShareDown(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(second); err != nil { // the point is still mounted; its folder is gone
		t.Fatal(err)
	}

	saved := shareResumeEvery
	shareResumeEvery = 5 * time.Millisecond
	t.Cleanup(func() { shareResumeEvery = saved })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.srv.ResumeSharesLoop(ctx)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // several looks
	cancel()
	<-done

	select {
	case got := <-e.scans.done:
		t.Fatalf("library %d was scanned, but its folder is refused", got.ID)
	default:
	}
	for _, id := range []int64{lib.ID, refusedLib.ID} {
		if got := e.sharePaused(t, id); !got.SharePaused || got.ShareDownAt == nil {
			t.Errorf("library %d = %+v, want the pause kept while a folder on its share is refused", id, got)
		}
	}
}

// TestResumeSharesLoopWaitsForAPointThatDoesNotAnswer: the loop keeps looking and leaves the pause
// alone until the point answers.
func TestResumeSharesLoopWaitsForAPointThatDoesNotAnswer(t *testing.T) {
	e := newEnv(t, true)
	e.shareDown = func(context.Context, string) bool { return true }
	e.ready()
	_, lib := e.addShareWithLibrary(t, "//nas/media")

	saved := shareResumeEvery
	shareResumeEvery = 5 * time.Millisecond
	t.Cleanup(func() { shareResumeEvery = saved })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.srv.ResumeSharesLoop(ctx)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // several looks
	cancel()
	<-done

	select {
	case got := <-e.scans.done:
		t.Fatalf("library %d was scanned while its point does not answer", got.ID)
	default:
	}
	if got := e.sharePaused(t, lib.ID); !got.SharePaused || got.ShareDownAt == nil {
		t.Errorf("library = %+v, want the pause kept while the point does not answer", got)
	}
}
