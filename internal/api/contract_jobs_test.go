// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Goldens for the job routes, from the live answers of the fixture. The UI's contract check compares each body
// against its exported type in types.ts. The neighbours answer has no exported type, so it has no golden yet.
// The fixture's clocks are fixed and its library folder is shown as /videos, so the goldens are the same each run.
func TestContractGoldensForJobs(t *testing.T) {
	f := newJobsFixture(t)
	// The done job's real probe pair: its Before and after table is part of the golden, so the UI's contract check
	// reads the rows against MediaRow.
	emitProbe(t, f, f.done, 1, "before", withBitRate(beforeMediaProbe(), 8_200_000))
	emitProbe(t, f, f.done, 1, "after", withBitRate(afterMediaProbe(), 950_000))
	scrub := func(rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		out.Code = rec.Code
		out.Body.WriteString(strings.ReplaceAll(rec.Body.String(), f.videos, "/videos"))
		return out
	}
	// The log commits on the sink's flush, so wait until the done job's lines are stored before writing its golden.
	if err := f.e.bus.WaitJob(context.Background(), f.done); err != nil {
		t.Fatal(err)
	}
	writeGolden(t, "jobs-list", "JobsPage", http.MethodGet, "/api/v2/jobs", scrub(f.get("/api/v2/jobs")))
	writeGolden(t, "job-get", "JobDetail", http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d", f.done),
		scrub(f.get(fmt.Sprintf("/api/v2/jobs/%d", f.done))))
	writeGolden(t, "job-events", "LogEvent[]", http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d/events", f.done),
		scrub(f.get(fmt.Sprintf("/api/v2/jobs/%d/events", f.done))))
	writeGolden(t, "job-history", "HistoryLine[]", http.MethodGet, fmt.Sprintf("/api/v2/jobs/%d/history", f.done),
		scrub(f.get(fmt.Sprintf("/api/v2/jobs/%d/history", f.done))))
	// A filtered list (the worker and state filters): the same JobsPage type, with the counts under the worker filter.
	writeGolden(t, "jobs-list-filtered", "JobsPage", http.MethodGet, "/api/v2/jobs?worker=local&state=done",
		scrub(f.get("/api/v2/jobs?worker=local&state=done")))
	// The actions answer (S3-6a): one id done and one refused, from the live route. Move to the top changes
	// the waiting job's pick order, which no other golden shows.
	writeGolden(t, "jobs-actions", "JobsActionDone", http.MethodPost, "/api/v2/jobs/actions",
		f.e.do(http.MethodPost, "/api/v2/jobs/actions",
			fmt.Sprintf(`{"action":"top","ids":[%d,%d]}`, f.waiting, f.done),
			write(map[string]string{"Cookie": f.cookie.String()}), false))
	// Run again (S3-6b): the done job runs again on its own row, and the answer is that job. Written last, since it
	// changes the job.
	writeGolden(t, "job-convert-again", "JobDetail", http.MethodPost, fmt.Sprintf("/api/v2/jobs/%d/convert-again", f.done),
		scrub(f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/jobs/%d/convert-again", f.done), "",
			write(map[string]string{"Cookie": f.cookie.String()}), false)))
}
