// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The transfer wire (/api/worker/v2/file and /upload): a no-mount job's bytes, both ways (proposal §3 "No mount",
// L-REM-4). The file call serves the original with Range, so an interrupted download goes on where it stopped. The
// upload call takes the result's parts the same way: HEAD says how many bytes are there, and a PUT appends exactly
// at that offset. The room kept for a part bounds what a paired machine can write on this disk.

// subtitleUploadCap is the room a subtitle part gets: far more than a subtitle needs, so a machine cannot fill the
// disk with one.
const subtitleUploadCap = 16 << 20

// maxSubtitleIndex bounds the subtitle part names an upload may make. The commit takes only the ones the plan
// names; anything else goes with the staging folder.
const maxSubtitleIndex = 63

// workerFile is GET /api/worker/v2/file/{id}/{attempt}/{lease}: the original's bytes. http.ServeContent answers
// Range, so a download that stopped goes on from what the machine already has.
func (s *Server) workerFile(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	job, source, _, ok := s.transferJob(w, r, rs)
	if !ok {
		return
	}
	f, err := os.Open(source)
	if err != nil {
		writeError(w, http.StatusConflict, "file_gone", "The job's file is no longer there, so there is nothing to download.", "", 0)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		internalError(w)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-SYP-Job", strconv.FormatInt(job.ID, 10))
	http.ServeContent(w, r, filepath.Base(source), st.ModTime(), f)
}

// workerUpload is HEAD or PUT /api/worker/v2/upload/{id}/{attempt}/{lease}: how much of a part arrived, and the
// part's next bytes. The video part is out<ext> and a subtitle part is sub.<index>.srt, both in the staging folder
// the commit reads.
func (s *Server) workerUpload(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	job, source, size, ok := s.transferJob(w, r, rs)
	if !ok {
		return
	}
	name, limit, ok := transferPart(w, r, job, source, size)
	if !ok {
		return
	}
	have := int64(0)
	if st, err := os.Stat(name); err == nil {
		have = st.Size()
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(have, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	off, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		off = 0
	}
	if off != have { // a resume must go on exactly where the file ends
		writeError(w, http.StatusConflict, "offset_mismatch",
			fmt.Sprintf("This upload has %d bytes; go on from there.", have), "uploadOffset", 0)
		return
	}
	if have >= limit {
		tooLarge(w, name, limit)
		return
	}
	if err := makeStaging(filepath.Dir(name), 0o700); err != nil {
		if unwritableFolder(w, err, source) {
			return
		}
		internalError(w)
		return
	}
	f, err := openPart(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		if unwritableFolder(w, err, source) {
			return
		}
		internalError(w)
		return
	}
	n, cerr := io.Copy(f, http.MaxBytesReader(w, r.Body, limit-have))
	var big *http.MaxBytesError
	if errors.As(cerr, &big) {
		f.Close()
		tooLarge(w, name, limit)
		return
	}
	if err := f.Close(); cerr == nil {
		cerr = err
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(have+n, 10))
	if cerr != nil { // what arrived stays: the machine goes on from Upload-Offset
		writeError(w, http.StatusServiceUnavailable, "upload_interrupted",
			"The upload stopped; go on from Upload-Offset.", "", 0)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Bytes int64 `json:"bytes"`
	}{have + n})
}

// transferJob is the job a file or upload call names, held by this machine under the lease in the path. It checks
// the row is still this worker's at this attempt and renews the lease, as every call on the wire does; a lease the
// sweep took back answers 409 lease_gone.
func (s *Server) transferJob(w http.ResponseWriter, r *http.Request, rs *Deps) (jobs.Job, string, int64, bool) {
	ctx := r.Context()
	if !workerTransport(w, r) {
		return jobs.Job{}, "", 0, false
	}
	token, ok := bearerToken(r)
	if !ok {
		writeWorkerToken(w)
		return jobs.Job{}, "", 0, false
	}
	wk, err := s.remoteStore(rs).Hello(ctx, token, workerProtocol(r))
	if errors.Is(err, remote.ErrBadToken) {
		writeWorkerToken(w)
		return jobs.Job{}, "", 0, false
	}
	if err != nil {
		internalError(w)
		return jobs.Job{}, "", 0, false
	}
	if !s.workerVersion(w, r, true) {
		return jobs.Job{}, "", 0, false
	}
	attempt, _ := strconv.Atoi(r.PathValue("attempt"))
	jobID, attempt, ok := leaseTarget(w, r.PathValue("id"), attempt, r.PathValue("lease"))
	if !ok {
		return jobs.Job{}, "", 0, false
	}
	s.sweepLeases(ctx)
	job, err := rs.Jobs.Get(ctx, jobID)
	if errors.Is(err, jobs.ErrNotFound) {
		writeLeaseGone(w)
		return jobs.Job{}, "", 0, false
	}
	if err != nil {
		internalError(w)
		return jobs.Job{}, "", 0, false
	}
	if job.State != jobs.Running || job.Attempt != attempt || job.WorkerID != wk.ID {
		writeLeaseGone(w)
		return jobs.Job{}, "", 0, false
	}
	if err := rs.Jobs.RenewLease(ctx, jobID, attempt, r.PathValue("lease"), rs.now().Add(remote.LeaseFor)); err != nil {
		if errors.Is(err, jobs.ErrLeaseGone) {
			writeLeaseGone(w)
			return jobs.Job{}, "", 0, false
		}
		internalError(w)
		return jobs.Job{}, "", 0, false
	}
	source, size, err := s.jobSource(ctx, rs, job)
	if err != nil {
		writeError(w, http.StatusConflict, "file_gone",
			"The job's file is no longer in its library, so there is nothing to transfer.", "", 0)
		return jobs.Job{}, "", 0, false
	}
	return job, source, size, true
}

// jobSource is the original's path on this server and its size as the scan recorded it, from the job's library
// and the file's row.
func (s *Server) jobSource(ctx context.Context, rs *Deps, job jobs.Job) (string, int64, error) {
	lib, err := rs.Catalog.GetLibrary(ctx, job.LibraryID)
	if err != nil {
		return "", 0, err
	}
	f, err := rs.Catalog.File(ctx, job.FileID)
	if err != nil {
		return "", 0, err
	}
	return filepath.Join(lib.Path, filepath.FromSlash(f.RelPath)), f.Size, nil
}

// transferPart names the part the call is about and the room it gets. The video is out<ext>, and a subtitle is
// sub.<index>.srt, both in the job's staging folder. The video's room is the original's own size: a result that does
// not beat it is never placed, so its bytes are never worth taking. A subtitle keeps the 16 MB cap.
func transferPart(w http.ResponseWriter, r *http.Request, job jobs.Job, source string, sourceSize int64) (string, int64, bool) {
	lease := r.PathValue("lease")
	if !remote.IsLeaseID(lease) {
		writeError(w, http.StatusBadRequest, "invalid_request", "This call doesn't name a lease.", "", 0)
		return "", 0, false
	}
	folder := transferFolder(source, job.ID, lease)
	part := r.URL.Query().Get("part")
	if part == "" {
		part = "video"
	}
	switch part {
	case "video":
		if sourceSize < 0 {
			sourceSize = 0
		}
		return filepath.Join(folder, "out"+filepath.Ext(source)), sourceSize, true
	case "sub":
		index, err := strconv.Atoi(r.URL.Query().Get("index"))
		if err != nil || index < 0 || index > maxSubtitleIndex {
			writeError(w, http.StatusBadRequest, "invalid_request", "An upload part is video, or sub with a subtitle's index.", "part", 0)
			return "", 0, false
		}
		return encode.StagedSidecar(folder, index), subtitleUploadCap, true
	}
	writeError(w, http.StatusBadRequest, "invalid_request", "An upload part is video, or sub with a subtitle's index.", "part", 0)
	return "", 0, false
}

// makeStaging and openPart are the two writes an upload makes into the library's folder. They are variables so a test
// can make the write fail the way a read-only folder does on any system: a read-only attribute does not stop file
// creation on Windows, so chmod cannot be the test's only way to reach this answer.
var (
	makeStaging = os.MkdirAll
	openPart    = os.OpenFile
)

// unwritableFolder answers a staging write the library's folder will not take (permission denied, or a read-only
// filesystem). The answer is the same on every try until someone changes the folder, so it is a permanent 403 the
// worker reports as the job's failure, with the sentence to act on. Any other write error stays a 500: the server's
// trouble, which the lease puts the job back for.
func unwritableFolder(w http.ResponseWriter, err error, source string) bool {
	if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EROFS) {
		return false
	}
	writeError(w, http.StatusForbidden, "library_not_writable",
		"The server can't write to "+filepath.Dir(source)+": check the folder's permissions.", "", 0)
	return true
}

// transferFolder is where a no-mount job's uploaded parts wait for the commit: a private staging folder beside the
// destination, named for the job and its lease. It reads as .<stem>.job<N>.<lease>.syp-tmp to safety.SweepJob, so a
// later attempt or the lease sweep finds it, and another attempt's lease can never share it.
func transferFolder(source string, jobID int64, lease string) string {
	base := filepath.Base(source)
	stem := strings.ReplaceAll(strings.TrimSuffix(base, filepath.Ext(base)), "*", "_")
	return filepath.Join(filepath.Dir(source), "."+stem+fmt.Sprintf(".job%d", jobID)+"."+lease+".syp-tmp")
}

// tooLarge refuses a part past the room kept for it: its bytes go, so the staging folder cannot grow past the room,
// and the machine reports the result as one that is not smaller (the original is kept).
func tooLarge(w http.ResponseWriter, name string, limit int64) {
	_ = os.Truncate(name, 0)
	writeError(w, http.StatusRequestEntityTooLarge, "too_large",
		"This file is larger than the room kept for it on the destination disk ("+uploadSize(limit)+"), so the original was kept.", "", 0)
}

// uploadSize is a byte count as the page's sentences name it.
func uploadSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
