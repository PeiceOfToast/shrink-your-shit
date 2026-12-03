// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The transfer wire (remote workers PR 4, plan L-REM-4): a no-mount job's original with Range, and its result's
// parts with an offset. These tests are the server's side: what each call answers, and what it writes.

// nomountCase is one claimed no-mount job with bytes on disk: the machine's token, the claim, and the original's
// path on this server.
type nomountCase struct {
	e      *env
	a      joinStateWireJSON
	lib    library.Library
	job    remote.ClaimedJob
	source string
}

func newNomountCase(t *testing.T, content string) *nomountCase {
	t.Helper()
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	if rec := patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(lib.ID, 10), "", "read_write"),
	}})); rec.Code != http.StatusOK {
		t.Fatalf("save a library with no folder = %d %s", rec.Code, rec.Body)
	}
	source := filepath.Join(lib.Path, "one.mkv")
	if err := os.WriteFile(source, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	enqueueJob(t, e, lib, "one.mkv")
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil || c.Job.Transfer == nil {
		t.Fatalf("the claim = %+v; want a no-mount job with transfer calls", c.Job)
	}
	return &nomountCase{e: e, a: a, lib: lib, job: *c.Job, source: source}
}

// transfer sends one worker call with its token and the given headers.
func (c *nomountCase) transfer(method, path, body string, headers map[string]string) (int, http.Header, string) {
	h := workerAuth(c.a.Token)
	for k, v := range headers {
		h[k] = v
	}
	rec := c.e.do(method, path, body, h, false)
	return rec.Code, rec.Header(), rec.Body.String()
}

// partPath is the upload call for one part of the job's result.
func (c *nomountCase) partPath(part string, index int) string {
	return c.job.Transfer.Upload + "?part=" + part + "&index=" + strconv.Itoa(index)
}

// partFile is where a part lands in the job's staging folder.
func (c *nomountCase) partFile(t *testing.T, name string) string {
	t.Helper()
	jobID, err := strconv.ParseInt(c.job.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(transferFolder(c.source, jobID, c.job.LeaseID), name)
}

// TestNoMountDownloadResumesWithRange: the original's bytes are served whole, and a Range goes on from what the
// machine already has.
func TestNoMountDownloadResumesWithRange(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	code, _, body := c.transfer(http.MethodGet, c.job.Transfer.File, "", nil)
	if code != http.StatusOK || body != "0123456789" {
		t.Fatalf("the whole file = %d %q; want 200 and every byte", code, body)
	}
	code, h, body := c.transfer(http.MethodGet, c.job.Transfer.File, "", map[string]string{"Range": "bytes=4-"})
	if code != http.StatusPartialContent || body != "456789" {
		t.Fatalf("the resumed file = %d %q; want 206 and the bytes after four", code, body)
	}
	if got := h.Get("Content-Range"); got != "bytes 4-9/10" {
		t.Errorf("Content-Range = %q; want bytes 4-9/10", got)
	}
}

// TestNoMountUploadResumesAtTheOffset: a part goes in two pieces, the second exactly where the first ended, and the
// two make the file.
func TestNoMountUploadResumesAtTheOffset(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	path := c.partPath("video", 0)
	code, h, body := c.transfer(http.MethodPut, path, "abc", map[string]string{"Upload-Offset": "0"})
	if code != http.StatusOK || h.Get("Upload-Offset") != "3" {
		t.Fatalf("the first piece = %d %s offset %q; want 200, 3 bytes", code, body, h.Get("Upload-Offset"))
	}
	code, h, body = c.transfer(http.MethodHead, path, "", nil)
	if code != http.StatusOK || h.Get("Upload-Offset") != "3" {
		t.Fatalf("the part's state = %d %s offset %q; want 200 and 3 bytes there", code, body, h.Get("Upload-Offset"))
	}
	code, h, body = c.transfer(http.MethodPut, path, "def", map[string]string{"Upload-Offset": "3"})
	if code != http.StatusOK || h.Get("Upload-Offset") != "6" {
		t.Fatalf("the second piece = %d %s offset %q; want 200, 6 bytes", code, body, h.Get("Upload-Offset"))
	}
	got, err := os.ReadFile(c.partFile(t, "out.mkv"))
	if err != nil || string(got) != "abcdef" {
		t.Fatalf("the part on disk = %q, %v; want abcdef", got, err)
	}
}

// TestNoMountUploadAtTheWrongOffsetIsRefused: a PUT that does not meet the part's end is a 409 naming the true
// offset, and what arrived stays.
func TestNoMountUploadAtTheWrongOffsetIsRefused(t *testing.T) {
	c := newNomountCase(t, "0123456789")
	path := c.partPath("video", 0)
	if code, _, body := c.transfer(http.MethodPut, path, "abc", map[string]string{"Upload-Offset": "0"}); code != http.StatusOK {
		t.Fatalf("the first piece = %d %s", code, body)
	}
	code, h, body := c.transfer(http.MethodPut, path, "xyz", map[string]string{"Upload-Offset": "1"})
	if code != http.StatusConflict || !jsonHasText(body, `"code":"offset_mismatch"`) {
		t.Fatalf("the wrong offset = %d %s; want 409 offset_mismatch", code, body)
	}
	if h.Get("Upload-Offset") != "3" {
		t.Errorf("the refusal's Upload-Offset = %q; want 3, the bytes really there", h.Get("Upload-Offset"))
	}
	got, err := os.ReadFile(c.partFile(t, "out.mkv"))
	if err != nil || string(got) != "abc" {
		t.Fatalf("the part after the refusal = %q, %v; want abc", got, err)
	}
}

// TestNoMountUploadStopsAtTheRoom: a video past the original's size and a subtitle past 16 MB are refused with
// too_large, the part is emptied, and the machine can report the original kept.
func TestNoMountUploadStopsAtTheRoom(t *testing.T) {
	c := newNomountCase(t, "0123456789") // the scan's row says 1000 bytes: the video's room
	path := c.partPath("video", 0)
	code, _, body := c.transfer(http.MethodPut, path, string(make([]byte, 1001)), map[string]string{"Upload-Offset": "0"})
	if code != http.StatusRequestEntityTooLarge || !jsonHasText(body, `"code":"too_large"`) {
		t.Fatalf("a video past the room = %d %s; want 413 too_large", code, body)
	}
	if st, err := os.Stat(c.partFile(t, "out.mkv")); err == nil && st.Size() != 0 {
		t.Errorf("the refused video part is %d bytes; want it emptied", st.Size())
	}
	sub := c.partPath("sub", 0)
	code, _, body = c.transfer(http.MethodPut, sub, string(make([]byte, subtitleUploadCap+1)), map[string]string{"Upload-Offset": "0"})
	if code != http.StatusRequestEntityTooLarge || !jsonHasText(body, `"code":"too_large"`) {
		t.Fatalf("a subtitle past 16 MB = %d %s; want 413 too_large", code, body)
	}
	// The exact room is taken: 1000 bytes of video is allowed.
	code, _, body = c.transfer(http.MethodPut, path, string(make([]byte, 1000)), map[string]string{"Upload-Offset": "0"})
	if code != http.StatusOK {
		t.Fatalf("a video of exactly the room = %d %s; want 200", code, body)
	}
}

// jsonHasText reports whether the body carries s.
func jsonHasText(body, s string) bool {
	return len(body) > 0 && strings.Contains(body, s)
}

// TestNoMountUploadToAReadOnlyLibraryEndsWithAReason: the library's folder refuses the staging write, so the upload is
// a permanent 403 with a sentence the job can carry, not a 500 the worker goes round on. The write is injected rather
// than made by chmod: a read-only attribute does not stop file creation on Windows, so the test would pass or fail
// there by the OS, not by the code. The original is untouched and nothing is staged.
func TestNoMountUploadToAReadOnlyLibraryEndsWithAReason(t *testing.T) {
	refused := func(op, path string) error { return &fs.PathError{Op: op, Path: path, Err: fs.ErrPermission} }
	for _, which := range []string{"staging folder", "part file"} {
		t.Run(which, func(t *testing.T) {
			c := newNomountCase(t, "0123456789")
			if which == "staging folder" {
				old := makeStaging
				makeStaging = func(dir string, perm fs.FileMode) error { return refused("mkdir", dir) }
				t.Cleanup(func() { makeStaging = old })
			} else {
				old := openPart
				openPart = func(name string, flag int, perm fs.FileMode) (*os.File, error) { return nil, refused("open", name) }
				t.Cleanup(func() { openPart = old })
			}
			code, _, body := c.transfer(http.MethodPut, c.partPath("video", 0), "abc", map[string]string{"Upload-Offset": "0"})
			if code != http.StatusForbidden || !jsonHasText(body, `"code":"library_not_writable"`) {
				t.Fatalf("the upload into a refused %s = %d %s; want 403 library_not_writable", which, code, body)
			}
			if !jsonHasText(body, "check the folder's permissions") {
				t.Errorf("the refusal carries no sentence to act on: %s", body)
			}
			if got, err := os.ReadFile(c.source); err != nil || string(got) != "0123456789" {
				t.Fatalf("the original after the refusal = %q, %v; want it untouched", got, err)
			}
			if _, err := os.Stat(c.partFile(t, "out.mkv")); err == nil {
				t.Fatal("a part was staged into a refused folder")
			}
		})
	}
}
