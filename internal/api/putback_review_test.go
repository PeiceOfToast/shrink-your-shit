// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// TestPutBackDropsItsSavingFromInTrashBytes: a converted file smaller than its original leaves a saving in the trash
// (25 - 5 = 20). Putting the original back takes the copy out of the trash, so the figure drops to 0.
func TestPutBackDropsItsSavingFromInTrashBytes(t *testing.T) {
	f := newJobsFixture(t)
	lib := t.TempDir()
	orig := filepath.Join(lib, "movie.mkv")
	staged := filepath.Join(lib, "out.staged.mkv")
	if err := os.WriteFile(orig, []byte("ORIGINAL-BYTES-0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("SMALL"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := safety.Swap(context.Background(), safety.NewJournal(f.e.db), safety.SwapPlan{
		JobID: f.done, Original: orig, Staged: staged, Final: orig, KeepDays: 7,
	}); err != nil {
		t.Fatalf("swap: %v", err)
	}
	var id int64
	if err := f.e.db.Read().QueryRow(`SELECT id FROM replace_journal ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	inTrash := func() int64 {
		rec := f.get("/api/v2/overview")
		if rec.Code != http.StatusOK {
			t.Fatalf("overview status %d, body %s", rec.Code, rec.Body)
		}
		var o struct {
			Freed struct {
				InTrashBytes int64 `json:"inTrashBytes"`
			} `json:"freed"`
		}
		decodeInto(t, rec, &o)
		return o.Freed.InTrashBytes
	}
	if got := inTrash(); got != 20 {
		t.Fatalf("before the put back: inTrashBytes = %d; want 20 (25 kept less 5 converted)", got)
	}
	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", id), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: status %d, body %s", rec.Code, rec.Body)
	}
	if got := inTrash(); got != 0 {
		t.Errorf("after the put back: inTrashBytes = %d; want 0", got)
	}
}

// TestOnDiskSaysAJobThatDoesNotExistIsNotFound: an id with no job is job_not_found, not the journal's not_replace.
func TestOnDiskSaysAJobThatDoesNotExistIsNotFound(t *testing.T) {
	f := newJobsFixture(t)
	rec := f.get("/api/v2/jobs/999999/on-disk")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "job_not_found") {
		t.Errorf("on-disk for a missing job = %d %s; want 404 job_not_found", rec.Code, rec.Body)
	}
}
