// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// onDiskMatches asks GET /api/v2/jobs/{id}/on-disk and returns the matches answer.
func onDiskMatches(t *testing.T, e *env, cookie string, id int64) string {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/jobs/"+fmt.Sprint(id)+"/on-disk", "", map[string]string{"Cookie": cookie}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var out struct {
		Matches string `json:"matches"`
	}
	decodeInto(t, rec, &out)
	return out.Matches
}

// TestOnDiskSaysWhichFileIsThere walks the four answers after a real swap: the converted file is in place (result),
// the original is back (original), something else was written (changed), and nothing is there (missing).
func TestOnDiskSaysWhichFileIsThere(t *testing.T) {
	e := newEnv(t, true)
	setup := e.setup()
	cookie := setup.String()
	_, final, id := replacedFixture(t, e, false)

	if got := onDiskMatches(t, e, cookie, id); got != "result" {
		t.Errorf("after the swap matches = %q, want result", got)
	}

	// The original's bytes at its old modified time: the put-back file.
	row, _, ok, err := safety.ForJob(context.Background(), e.db, 1)
	if err != nil || !ok {
		t.Fatalf("ForJob: ok=%v err=%v", ok, err)
	}
	if err := os.WriteFile(final, []byte("ORIGINAL-BYTES-0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(final, time.Now(), time.Unix(0, row.Orig.MTime)); err != nil {
		t.Fatal(err)
	}
	if got := onDiskMatches(t, e, cookie, id); got != "original" {
		t.Errorf("original bytes at the original time: matches = %q, want original", got)
	}

	if err := os.WriteFile(final, []byte("EDITED BY HAND"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := onDiskMatches(t, e, cookie, id); got != "changed" {
		t.Errorf("hand-edited file: matches = %q, want changed", got)
	}

	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodGet, "/api/v2/jobs/"+fmt.Sprint(id)+"/on-disk", "", map[string]string{"Cookie": cookie}, false)
	var out struct {
		Exists  bool   `json:"exists"`
		Matches string `json:"matches"`
	}
	decodeInto(t, rec, &out)
	if out.Matches != "missing" || out.Exists {
		t.Errorf("gone: matches=%q exists=%v, want missing and false", out.Matches, out.Exists)
	}
}

// TestOnDiskRefusesAJobThatDidNotReplace: a job with no swap has nothing on disk to check (409 not_replace).
func TestOnDiskRefusesAJobThatDidNotReplace(t *testing.T) {
	// A real job with no swap is 409 not_replace; a job id that does not exist is 404 (see putback_review_test.go).
	f := newJobsFixture(t)
	rec := f.get(fmt.Sprintf("/api/v2/jobs/%d/on-disk", f.waiting))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, body %s, want 409", rec.Code, rec.Body)
	}
}

// TestOnDiskAnswersTheStatWhenTheProbeHangs: a probe that never returns is cut off at the timeout. The answer is still
// 200 with matches from the stat, and video null.
func TestOnDiskAnswersTheStatWhenTheProbeHangs(t *testing.T) {
	e := newEnv(t, true)
	setup := e.setup()
	cookie := setup.String()
	_, _, id := replacedFixture(t, e, false)

	prevProbe, prevTimeout := onDiskProbe, onDiskProbeTimeout
	t.Cleanup(func() { onDiskProbe, onDiskProbeTimeout = prevProbe, prevTimeout })
	onDiskProbeTimeout = 50 * time.Millisecond
	onDiskProbe = func(ctx context.Context, _ string) (media.Info, error) {
		<-ctx.Done() // blocks until the handler gives up
		return media.Info{}, ctx.Err()
	}

	rec := e.do(http.MethodGet, "/api/v2/jobs/"+fmt.Sprint(id)+"/on-disk", "", map[string]string{"Cookie": cookie}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s; want 200", rec.Code, rec.Body)
	}
	var out struct {
		Exists  bool            `json:"exists"`
		Matches string          `json:"matches"`
		Video   json.RawMessage `json:"video"`
	}
	decodeInto(t, rec, &out)
	if out.Matches != "result" || !out.Exists || string(out.Video) != "null" {
		t.Errorf("hung probe: matches=%q exists=%v video=%s; want result, true, null", out.Matches, out.Exists, out.Video)
	}
}
