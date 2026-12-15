// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

// TestJobDoneFrameCarriesItsLibrary: the shell routes a done line to its library, so the frame must name it.
func TestJobDoneFrameCarriesItsLibrary(t *testing.T) {
	f := newJobsFixture(t)
	job, err := f.q.Get(context.Background(), f.done)
	if err != nil {
		t.Fatal(err)
	}
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "0")
	defer body.Close()

	want := strconv.FormatInt(job.LibraryID, 10)
	wantJob := strconv.FormatInt(f.done, 10)
	var data map[string]any
	nextWhere(t, frames, 5*time.Second, "this job's done frame", func(fr sseFrame) bool {
		if fr.event != "job.done" {
			return false
		}
		data = nil
		if err := json.Unmarshal([]byte(fr.data), &data); err != nil {
			t.Fatal(err)
		}
		return data["jobId"] == wantJob // another job ended in the fixture; keep looking
	})
	if data["libraryId"] != want {
		t.Fatalf("job.done libraryId = %v; want %s", data["libraryId"], want)
	}
}
