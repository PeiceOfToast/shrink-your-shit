// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"fmt"
	"net/http"
	"testing"
)

// TestPutBackShowsOnTheJobAndItsDetail: once the original is put back, the job says so (putBack with a time) and its
// detail reads the original as restored. Before the put back neither is there.
func TestPutBackShowsOnTheJobAndItsDetail(t *testing.T) {
	f := newJobsFixture(t)
	_, _, id := replacedFixtureFor(t, f.e, false, f.done)

	type detail struct {
		PutBack *struct {
			At string `json:"at"`
		} `json:"putBack"`
		Original struct {
			Action string `json:"action"`
		} `json:"original"`
	}
	get := func() detail {
		rec := f.get(fmt.Sprintf("/api/v2/jobs/%d", f.done))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d, body %s", rec.Code, rec.Body)
		}
		var d detail
		decodeInto(t, rec, &d)
		return d
	}
	if d := get(); d.PutBack != nil || d.Original.Action == "restored" {
		t.Fatalf("before the put back: putBack=%+v action=%q", d.PutBack, d.Original.Action)
	}

	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", id), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: status %d, body %s", rec.Code, rec.Body)
	}

	d := get()
	if d.PutBack == nil || d.PutBack.At == "" {
		t.Fatalf("after the put back: putBack = %+v, want a time", d.PutBack)
	}
	if d.Original.Action != "restored" {
		t.Errorf("original.action = %q, want restored", d.Original.Action)
	}
}

// TestTrashItemCarriesTheJobAndItsSizes: a kept original names its job, the sizes before and after the swap, and when
// the job converted, so the page can show what the swap did.
func TestTrashItemCarriesTheJobAndItsSizes(t *testing.T) {
	f := newJobsFixture(t)
	_, _, id := replacedFixtureFor(t, f.e, false, f.done)
	rec := f.get("/api/v2/trash")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var items []struct {
		ID          string  `json:"id"`
		JobID       *int64  `json:"jobId"`
		BeforeBytes *int64  `json:"beforeBytes"`
		AfterBytes  *int64  `json:"afterBytes"`
		ConvertedAt *string `json:"convertedAt"`
	}
	decodeInto(t, rec, &items)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	it := items[0]
	if it.ID != fmt.Sprint(id) || it.JobID == nil || *it.JobID != f.done {
		t.Errorf("jobId = %v (id %q), want %d", it.JobID, it.ID, f.done)
	}
	if it.BeforeBytes == nil || *it.BeforeBytes != int64(len("ORIGINAL-BYTES-0123456789")) {
		t.Errorf("beforeBytes = %v, want the original's length", it.BeforeBytes)
	}
	if it.AfterBytes == nil || *it.AfterBytes != int64(len("NEW-BYTES-ABCDEFGHIJKLMNOP")) {
		t.Errorf("afterBytes = %v, want the converted length", it.AfterBytes)
	}
	if it.ConvertedAt == nil || *it.ConvertedAt == "" {
		t.Errorf("convertedAt = %v, want a time", it.ConvertedAt)
	}
}

// TestPutBackTakesTheSavingOutOfTheFreedTotals: a put-back job's saving leaves the Dashboard's freed total, because
// the converted copy is gone and the original is back. (inTrashBytes is not asserted: its figure comes from the trash
// entries' byte counts, which this fixture does not set.)
func TestPutBackTakesTheSavingOutOfTheFreedTotals(t *testing.T) {
	f := newJobsFixture(t)
	_, _, id := replacedFixtureFor(t, f.e, false, f.done)
	type freed struct {
		Freed struct {
			TotalBytes int64 `json:"totalBytes"`
		} `json:"freed"`
	}
	read := func() freed {
		rec := f.get("/api/v2/overview")
		if rec.Code != http.StatusOK {
			t.Fatalf("overview status %d, body %s", rec.Code, rec.Body)
		}
		var o freed
		decodeInto(t, rec, &o)
		return o
	}
	before := read()
	if before.Freed.TotalBytes <= 0 {
		t.Fatalf("before the put back: freed %+v; want a saving counted", before.Freed)
	}
	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", id), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: status %d, body %s", rec.Code, rec.Body)
	}
	after := read()
	if after.Freed.TotalBytes != 0 {
		t.Errorf("after the put back: freed %+v; want totalBytes 0", after.Freed)
	}
}

// TestPutBackTakesTheSavingOutOfTheLibrarySavedFigure: the library row's saved bytes come from the same tally as the
// summary, so a put-back job's saving leaves the library's figure too.
func TestPutBackTakesTheSavingOutOfTheLibrarySavedFigure(t *testing.T) {
	f := newJobsFixture(t)
	_, _, id := replacedFixtureFor(t, f.e, false, f.done)
	saved := func() int64 {
		rec := f.get("/api/v2/libraries")
		if rec.Code != http.StatusOK {
			t.Fatalf("libraries status %d, body %s", rec.Code, rec.Body)
		}
		var libs []struct {
			SavedBytes int64 `json:"savedBytes"`
		}
		decodeInto(t, rec, &libs)
		if len(libs) == 0 {
			t.Fatal("no libraries")
		}
		return libs[0].SavedBytes
	}
	if before := saved(); before <= 0 {
		t.Fatalf("before the put back: saved %d; want the job's saving counted", before)
	}
	rec := f.e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", id), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: status %d, body %s", rec.Code, rec.Body)
	}
	if after := saved(); after != 0 {
		t.Errorf("after the put back: saved %d; want 0", after)
	}
}
