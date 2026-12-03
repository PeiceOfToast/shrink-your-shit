// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
	"github.com/PeiceOfToast/shrink-your-shit/internal/safety"
)

// onDiskProbeTimeout bounds the video re-probe of GET /on-disk. A variable so a test can make it short.
var onDiskProbeTimeout = 5 * time.Second

// onDiskProbe probes a file for its video; a variable so a test can block it.
var onDiskProbe = media.Probe

// onDiskVideo is the video of the file on disk now: codec and size of its first video track.
type onDiskVideo struct {
	Codec  string `json:"codec"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// onDiskJSON is GET /api/v2/jobs/{id}/on-disk: what is at the job's final path right now. matches says which of the
// job's two files it is, by size and modified time only (no hash: a multi-GB read each time the page opens).
type onDiskJSON struct {
	CheckedAt  string       `json:"checkedAt"`
	Path       string       `json:"path"`
	Exists     bool         `json:"exists"`
	SizeBytes  *int64       `json:"sizeBytes"`
	ModifiedAt *string      `json:"modifiedAt"`
	Video      *onDiskVideo `json:"video"`
	Matches    string       `json:"matches"`
}

// onDisk is GET /api/v2/jobs/{id}/on-disk. A job with no swap in the journal has nothing to check (409 not_replace).
// The video is probed from the file on each request: no before- or after-probe is stored on the job.
func (s *Server) onDisk(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	id, ok := parseJobID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
		return
	}
	ctx := r.Context()
	row, _, swapped, err := safety.ForJob(ctx, rs.DB, id)
	if err != nil {
		internalError(w)
		return
	}
	if !swapped {
		// No swap and no job: the id is wrong, not a job that did not replace a file.
		if _, err := rs.Jobs.Get(ctx, id); errors.Is(err, jobs.ErrNotFound) {
			writeError(w, http.StatusNotFound, "job_not_found", "That job doesn't exist.", "", 0)
			return
		} else if err != nil {
			internalError(w)
			return
		}
		writeError(w, http.StatusConflict, "not_replace", "This job didn't replace a file, so there is nothing on disk to check.", "", 0)
		return
	}
	out := onDiskJSON{CheckedAt: time.Now().UTC().Format(time.RFC3339), Path: row.Final, Matches: "missing"}
	fi, err := os.Stat(row.Final)
	if err != nil {
		// Any stat failure reads as missing: the page offers "Check again", and a stat error is not a server fault.
		writeJSON(w, http.StatusOK, out)
		return
	}
	size, mtime := fi.Size(), fi.ModTime()
	mod := mtime.UTC().Format(time.RFC3339)
	out.Exists = true
	out.SizeBytes = &size
	out.ModifiedAt = &mod
	switch {
	case size == row.New.Size && mtime.UnixNano() == row.New.MTime:
		out.Matches = "result"
	case size == row.Orig.Size && mtime.UnixNano() == row.Orig.MTime:
		out.Matches = "original"
	default:
		out.Matches = "changed"
	}
	// The probe is bounded: a slow or stuck read answers the stat alone, with video null, rather than holding the page.
	pctx, cancel := context.WithTimeout(ctx, onDiskProbeTimeout)
	defer cancel()
	if info, err := onDiskProbe(pctx, row.Final); err == nil && len(info.Video) > 0 {
		v := info.Video[0]
		out.Video = &onDiskVideo{Codec: v.Codec, Width: v.Width, Height: v.Height}
	}
	writeJSON(w, http.StatusOK, out)
}
