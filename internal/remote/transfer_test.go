// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
)

// The bytes half of a no-mount job: a download goes on from what it already has, an upload goes on from the offset
// the server answers, and a part past the room kept for it leaves the original in place (proposal §3 "No mount",
// L-REM-4).

// shortTransfer makes a test's retries quick.
func shortTransfer(t *testing.T) {
	t.Helper()
	old := transferWait
	transferWait = time.Millisecond
	t.Cleanup(func() { transferWait = old })
}

// TestADownloadGoesOnFromWhatItAlreadyHas: the first answer stops after three of the six bytes without saying so;
// the next call asks for what is missing, and the file ends whole.
func TestADownloadGoesOnFromWhatItAlreadyHas(t *testing.T) {
	shortTransfer(t)
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		switch r.Header.Get("Range") {
		case "":
			// Three of the six bytes, then the answer ends: a connection that went away.
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("abc"))
		case "bytes=3-":
			w.Header().Set("Content-Range", "bytes 3-5/6")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("def"))
		default:
			http.Error(w, "unexpected range", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	dest := filepath.Join(t.TempDir(), "one.mkv")
	if err := c.download(context.Background(), ClaimedJob{Transfer: &Transfer{File: "/file"}, Size: 6}, dest); err != nil {
		t.Fatalf("download = %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abcdef" {
		t.Fatalf("the download = %q; want the whole file", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ranges) != 2 || ranges[0] != "" || ranges[1] != "bytes=3-" {
		t.Fatalf("the calls asked for %q; the second must go on from the three bytes it had", ranges)
	}
}

// TestAnUploadGoesOnFromTheOffsetTheServerHas: the server already has three of the six bytes, and the machine puts
// only the other three.
func TestAnUploadGoesOnFromTheOffsetTheServerHas(t *testing.T) {
	shortTransfer(t)
	var mu sync.Mutex
	var putOffsets []string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "3")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			putOffsets = append(putOffsets, r.Header.Get("Upload-Offset"))
			body = b
			mu.Unlock()
			w.Header().Set("Upload-Offset", "6")
			_, _ = fmt.Fprintf(w, `{"bytes":%d}`, 3+len(b))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	file := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(file, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.uploadPart(context.Background(), ClaimedJob{Transfer: &Transfer{Upload: "/upload"}}, file, "video", 0); err != nil {
		t.Fatalf("upload = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(putOffsets) != 1 || putOffsets[0] != "3" || string(body) != "def" {
		t.Fatalf("the upload put %q at %q; want the three bytes the server did not have, at 3", body, putOffsets)
	}
}

// TestAnUploadRefusedForItsOffsetGoesOnFromTheServers: a part that grew between the head and the put answers
// offset_mismatch, and the next try goes on from the offset the server then answers.
func TestAnUploadRefusedForItsOffsetGoesOnFromTheServers(t *testing.T) {
	shortTransfer(t)
	var mu sync.Mutex
	heads, puts := 0, 0
	var body []byte
	var offsets []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			mu.Lock()
			heads++
			n := heads
			mu.Unlock()
			if n == 1 {
				w.Header().Set("Upload-Offset", "0")
			} else {
				w.Header().Set("Upload-Offset", "4")
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			mu.Lock()
			puts++
			mu.Unlock()
			if r.Header.Get("Upload-Offset") != "4" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"offset_mismatch","message":"This upload has 4 bytes; go on from there."}}`))
				return
			}
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			body = b
			offsets = append(offsets, r.Header.Get("Upload-Offset"))
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"bytes":%d}`, 4+len(b))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	file := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(file, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.uploadPart(context.Background(), ClaimedJob{Transfer: &Transfer{Upload: "/upload"}}, file, "video", 0); err != nil {
		t.Fatalf("upload = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 2 {
		t.Fatalf("%d puts; a refused offset is tried again from the server's", puts)
	}
	if len(offsets) != 1 || offsets[0] != "4" || string(body) != "ef" {
		t.Fatalf("the accepted put carried %q at %q; want the last two bytes at 4", body, offsets)
	}
}

// TestATooLargePartIsNotAskedAgain: the room kept for a part is gone, and asking again cannot bring it back, so the
// refusal is returned at once.
func TestATooLargePartIsNotAskedAgain(t *testing.T) {
	shortTransfer(t)
	var puts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			puts++
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"error":{"code":"too_large","message":"This file is larger than the room kept for it."}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	file := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(file, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := c.uploadPart(context.Background(), ClaimedJob{Transfer: &Transfer{Upload: "/upload"}}, file, "video", 0)
	var refused *transferError
	if !errors.As(err, &refused) || refused.Code != "too_large" {
		t.Fatalf("upload = %v; want the too_large refusal", err)
	}
	if puts != 1 {
		t.Fatalf("%d puts; a part past its room is not asked for again", puts)
	}
}

// transferServer is a fake transfer wire: the original's bytes down, each part's bytes up, kept by part name.
type transferServer struct {
	original []byte
	mu       sync.Mutex
	parts    map[string][]byte
}

func (s *transferServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(s.original)
	case http.MethodHead:
		s.mu.Lock()
		have := len(s.parts[partName(r)])
		s.mu.Unlock()
		w.Header().Set("Upload-Offset", fmt.Sprint(have))
		w.WriteHeader(http.StatusOK)
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		key := partName(r)
		s.mu.Lock()
		s.parts[key] = append(s.parts[key], b...)
		n := len(s.parts[key])
		s.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"bytes":%d}`, n)
	default:
		http.NotFound(w, r)
	}
}

func partName(r *http.Request) string {
	q := r.URL.Query()
	if q.Get("part") == "sub" {
		return "sub" + q.Get("index")
	}
	return "video"
}

// aNoMountJob is a claimed job from a library this machine does not see.
func aNoMountJob() ClaimedJob {
	lease := NewLeaseID()
	return ClaimedJob{
		ID: "7", Attempt: 1, LeaseID: lease, Name: "one.mkv", Size: 14,
		Transfer: &Transfer{File: TransferFile("7", 1, lease), Upload: TransferUpload("7", 1, lease)},
	}
}

// TestANoMountRunTransfersInAndTheResultBack: the original comes down, the run makes a smaller file and a subtitle
// in the lease's folder, both go back, and the report names the file but no folder of this machine's.
func TestANoMountRunTransfersInAndTheResultBack(t *testing.T) {
	shortTransfer(t)
	srv := &transferServer{original: []byte("original bytes"), parts: map[string][]byte{}}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	work := t.TempDir()
	c := &Client{Address: ts.URL, WorkDir: work}
	c.token = "test-token"
	made := []byte("smaller")
	srt := []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n")
	var gotSource []byte
	c.FlowRun = func(_ context.Context, in flow.RunInput, _ flow.Env) flow.Result {
		gotSource, _ = os.ReadFile(in.Source)
		staged := filepath.Join(in.StageBase, "staged.mkv")
		if err := os.WriteFile(staged, made, 0o600); err != nil {
			return flow.Result{Outcome: flow.OutcomeFatal, Message: err.Error()}
		}
		if err := os.WriteFile(encode.StagedSidecar(in.StageBase, 0), srt, 0o600); err != nil {
			return flow.Result{Outcome: flow.OutcomeFatal, Message: err.Error()}
		}
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: 14, SizeAfter: int64(len(made)),
			Staged: &flow.StagedRun{Folder: in.StageBase, Path: staged, Name: "one.mkv", SizeBefore: 14,
				SizeAfter: int64(len(made)), Sidecars: []flow.StagedPart{{Part: "en"}}}}
	}
	job := aNoMountJob()
	res := c.runJob(context.Background(), job, nil)

	if res.Verdict != "done" || res.Outcome != "smaller" {
		t.Fatalf("the result = %+v; want a smaller run reported done", res)
	}
	if string(gotSource) != "original bytes" {
		t.Fatalf("the run read %q; want the original the server sent", gotSource)
	}
	srv.mu.Lock()
	video, sub := string(srv.parts["video"]), string(srv.parts["sub0"])
	srv.mu.Unlock()
	if video != string(made) || sub != string(srt) {
		t.Fatalf("the uploads = %q, %q; want the run's file and its subtitle", video, sub)
	}
	if res.Staged == nil || res.Staged.Name != "one.mkv" || res.Staged.Folder != "" || res.Staged.Path != "" {
		t.Fatalf("the report = %+v; a no-mount machine names the file and no folder", res.Staged)
	}
	if len(res.Staged.Sidecars) != 1 || res.Staged.Sidecars[0].Part != "en" {
		t.Fatalf("the report's subtitles = %+v; want the run's one", res.Staged.Sidecars)
	}
	if _, err := os.Stat(filepath.Join(work, job.LeaseID)); !os.IsNotExist(err) {
		t.Fatalf("the lease's work folder is still there after the run (%v)", err)
	}
}

// TestARunWhoseResultIsTooLargeKeepsTheOriginal: a part past the room the server keeps cannot be put, so the run is
// reported as one that is not smaller and the original stays.
func TestARunWhoseResultIsTooLargeKeepsTheOriginal(t *testing.T) {
	shortTransfer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte("original bytes"))
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"error":{"code":"too_large","message":"This file is larger than the room kept for it on the destination disk, so the original was kept."}}`))
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	c.FlowRun = func(_ context.Context, in flow.RunInput, _ flow.Env) flow.Result {
		staged := filepath.Join(in.StageBase, "staged.mkv")
		_ = os.WriteFile(staged, []byte("smaller"), 0o600)
		return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: 14, SizeAfter: 7,
			Staged: &flow.StagedRun{Folder: in.StageBase, Path: staged, Name: "one.mkv", SizeBefore: 14, SizeAfter: 7}}
	}
	var said []Event
	res := c.runJob(context.Background(), aNoMountJob(), func(e Event) { said = append(said, e) })

	if res.Verdict != "done" || res.Outcome != string(flow.OutcomeBiggerKept) || res.Code != "upload.too_large" {
		t.Fatalf("the result = %+v; a part past its room leaves the original", res)
	}
	if res.Staged != nil {
		t.Fatalf("the result names a staged file it could not upload: %+v", res.Staged)
	}
	warned := false
	for _, e := range said {
		if e.Level == string(events.LevelWarn) && strings.Contains(e.Message, "room kept") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("the job's log = %+v; want a line saying why the original was kept", said)
	}
}

// aStagedSmallerRun is a FlowRun that makes a smaller file, for the tests that only care what the wire does with it.
func aStagedSmallerRun(_ context.Context, in flow.RunInput, _ flow.Env) flow.Result {
	staged := filepath.Join(in.StageBase, "staged.mkv")
	_ = os.WriteFile(staged, []byte("smaller"), 0o600)
	return flow.Result{Outcome: flow.OutcomeSmaller, SizeBefore: 14, SizeAfter: 7,
		Staged: &flow.StagedRun{Folder: in.StageBase, Path: staged, Name: "one.mkv", SizeBefore: 14, SizeAfter: 7}}
}

// TestAnUploadRefusedForGoodFailsTheJobWithItsCode: a 4xx the server will answer the same way every time (a part it
// cannot name, a source it cannot read) is not asked for again and not left to the lease, which would requeue the job
// for ever: the job ends failed, with the wire's code and the server's own sentence (review2-rw4, item 1).
func TestAnUploadRefusedForGoodFailsTheJobWithItsCode(t *testing.T) {
	shortTransfer(t)
	var puts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte("original bytes"))
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			puts++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"An upload part is video, or sub with a subtitle's index."}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	c.FlowRun = aStagedSmallerRun
	res := c.runJob(context.Background(), aNoMountJob(), nil)

	if res.Verdict != string(jobs.VerdictFail) || res.Code != "upload.refused" {
		t.Fatalf("the result = %+v; want the job failed with upload.refused", res)
	}
	if !strings.Contains(res.Reason, "An upload part is video") {
		t.Fatalf("the reason = %q; want the server's own sentence", res.Reason)
	}
	if puts != 1 {
		t.Fatalf("%d puts; a permanent refusal is not asked again", puts)
	}
}

// TestADownloadRefusedForGoodFailsTheJobWithItsCode: the same rule on the way in. A 403 that names why the original
// cannot be read ends the job at once; the run never starts.
func TestADownloadRefusedForGoodFailsTheJobWithItsCode(t *testing.T) {
	shortTransfer(t)
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		gets++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"The original is no longer there."}}`))
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	ran := false
	c.FlowRun = func(context.Context, flow.RunInput, flow.Env) flow.Result {
		ran = true
		return aStagedSmallerRun(context.Background(), flow.RunInput{}, flow.Env{})
	}
	res := c.runJob(context.Background(), aNoMountJob(), nil)

	if res.Verdict != string(jobs.VerdictFail) || res.Code != "download.refused" {
		t.Fatalf("the result = %+v; want the job failed with download.refused", res)
	}
	if res.Reason != "The original is no longer there." {
		t.Fatalf("the reason = %q; want the server's own sentence", res.Reason)
	}
	if ran || gets != 1 {
		t.Fatalf("the run ran = %v after %d gets; a permanent refusal ends the job at once", ran, gets)
	}
}

// TestAServerTroubleLeavesTheJobToItsLease: a 5xx is not a refusal, so it stays what it was: nothing is reported and
// the lease puts the job back, to be tried again.
func TestAServerTroubleLeavesTheJobToItsLease(t *testing.T) {
	shortTransfer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte("original bytes"))
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"upload_interrupted","message":"The upload was interrupted."}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	c.FlowRun = aStagedSmallerRun
	res := c.runJob(context.Background(), aNoMountJob(), nil)
	if res.Verdict != "" {
		t.Fatalf("the result = %+v; a server's trouble is not reported and the lease puts the job back", res)
	}
}

// TestAnUnwritableLibraryEndsTheJobWithItsReason: the server's permanent refusal of a part (its library is read-only)
// is asked once, and the run reports a failed job with the server's sentence, so the job ends instead of going back
// to the queue for ever.
func TestAnUnwritableLibraryEndsTheJobWithItsReason(t *testing.T) {
	shortTransfer(t)
	var puts int
	const sentence = "The server can't write to /srv/lib: check the folder's permissions."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			puts++
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"library_not_writable","message":"` + sentence + `"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	file := filepath.Join(t.TempDir(), "out.mkv")
	if err := os.WriteFile(file, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := ClaimedJob{Transfer: &Transfer{Upload: "/upload"}}
	err := c.uploadPart(context.Background(), job, file, "video", 0)
	res := transferResult(job, err, "upload", nil)
	if res.Verdict != "fail" || res.Code != "upload.refused" || res.Reason != sentence {
		t.Fatalf("the result = %+v; want a failed job with upload.refused and the server's sentence", res)
	}
	if puts != 1 {
		t.Fatalf("%d puts; a refusal that will not change is asked once", puts)
	}
}

// TestAChangedOriginalEndsTheJob: the server's copy is not the size the claim named (the file changed after its scan),
// so the same bytes come back on every try. The download is asked once, and the run reports a failed job with the
// sentence that says what to do, instead of an empty result the lease would put back for ever.
func TestAChangedOriginalEndsTheJob(t *testing.T) {
	shortTransfer(t)
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		gets++
		_, _ = w.Write([]byte("0123456789012345678901234567890123456789"))
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	job := aNoMountJob()
	job.Size = 10
	dest := filepath.Join(t.TempDir(), "one.mkv")
	err := c.download(context.Background(), job, dest)
	res := transferResult(job, err, "download", nil)
	if res.Verdict != "fail" || res.Code != "download.changed" || res.Reason == "" {
		t.Fatalf("the result = %+v; want a failed job with download.changed and a sentence", res)
	}
	if gets != 1 {
		t.Fatalf("%d downloads; a changed original is asked for once", gets)
	}
}

// TestAShrunkOriginalEndsTheJob: the first copy is short and ends cleanly, as a drop does; the resume then finds no
// bytes past it, which a drop cannot do, so the original is the changed one. The job ends after the second answer.
func TestAShrunkOriginalEndsTheJob(t *testing.T) {
	shortTransfer(t)
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets++
		if r.Header.Get("Range") == "" {
			_, _ = w.Write([]byte("abc"))
			return
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL}
	c.token = "test-token"
	job := aNoMountJob()
	job.Size = 6
	dest := filepath.Join(t.TempDir(), "one.mkv")
	err := c.download(context.Background(), job, dest)
	res := transferResult(job, err, "download", nil)
	if res.Verdict != "fail" || res.Code != "download.changed" {
		t.Fatalf("the result = %+v; want a failed job with download.changed", res)
	}
	if gets != 2 {
		t.Fatalf("%d downloads; want the first copy and one resume, then the end", gets)
	}
}
