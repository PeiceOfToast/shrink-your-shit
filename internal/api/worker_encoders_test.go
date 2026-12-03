// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// TestHelloCarriesTheWorkersEncoderReport: a paired machine's heartbeat carries what its detector found, and the
// worker page lists those families (the encoders API doc).
func TestHelloCarriesTheWorkersEncoderReport(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "nvenc", "label": "NVIDIA NVENC", "device": "/dev/dri/renderD128", "status": "ok",
			"codecs": []map[string]any{{"name": "hevc_nvenc", "ok": true}}},
		{"family": "cpu", "label": "CPU (x265)", "status": "ok",
			"codecs": []map[string]any{{"name": "libx265", "ok": true}}},
	}})
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	d := workerDetailOf(t, e, cookie, a.WorkerID)
	if len(d.Encoders) != 2 || d.Encoders[0].Family != "nvenc" || d.Encoders[1].Family != "cpu" {
		t.Fatalf("the page's encoders = %+v, want the nvenc family then the processor", d.Encoders)
	}
	if d.Encoders[0].Status != "ok" || d.Encoders[0].Device == nil || *d.Encoders[0].Device != "/dev/dri/renderD128" {
		t.Errorf("the nvenc family = %+v, want ok on its card", d.Encoders[0])
	}
}

// TestClaimNamesTheEncoderFamily: a lease carries the family the job got a place on, the first working family in the
// worker's order, and the attempt records it so the next claim counts that family's places (the encoders API doc).
func TestClaimNamesTheEncoderFamily(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": "Intel Quick Sync", "device": "/dev/dri/renderD128", "status": "ok",
			"codecs": []map[string]any{{"name": "hevc_qsv", "ok": true}}},
		{"family": "cpu", "label": "CPU (x265)", "status": "ok",
			"codecs": []map[string]any{{"name": "libx265", "ok": true}}},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job == nil {
		t.Fatal("the claim gave no job")
	}
	if c.Job.Family != "qsv" {
		t.Errorf("the lease's family = %q, want qsv (the worker's first working family)", c.Job.Family)
	}
}

// TestAFamilyWithNoSlotsTakesNoJob: the person set the card family off, so the lease gives the job the processor's
// family, and a processor at 0 slots takes nothing at all.
func TestAFamilyWithNoSlotsTakesNoJob(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": "Intel Quick Sync", "device": "/dev/dri/renderD128", "status": "ok",
			"codecs": []map[string]any{{"name": "hevc_qsv", "ok": true}}},
		{"family": "cpu", "label": "CPU (x265)", "status": "ok",
			"codecs": []map[string]any{{"name": "libx265", "ok": true}}},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	// Everything off: the worker takes no job, rather than the processor's.
	set := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "slots": 0}, {"family": "cpu", "slots": 0},
	}})
	if rec := patchWorkerAs(e, cookie, a.WorkerID, set); rec.Code != http.StatusOK {
		t.Fatalf("save the worker's encoders = %d %s", rec.Code, rec.Body)
	}
	c := claimed(t, claimAs(t, e, a.Token))
	if c.Job != nil {
		t.Fatalf("the claim gave job %s on a worker with every family off; want none", c.Job.ID)
	}
}

// TestAFullFamilyGetsOneLease: the family's slots say how many leases it may have at once, so a second job waits
// while the first is running on it, even though the worker is not finished (the encoders API doc).
func TestAFullFamilyGetsOneLease(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	lib := addTestLibrary(t, e, "Clips")
	mapForClaim(t, e, cookie, a, lib)
	enqueueJob(t, e, lib, "one.mkv")
	enqueueJob(t, e, lib, "two.mkv")
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": "Intel Quick Sync", "device": "/dev/dri/renderD128", "status": "ok",
			"codecs": []map[string]any{{"name": "hevc_qsv", "ok": true}}},
		{"family": "cpu", "label": "CPU (x265)", "status": "ok",
			"codecs": []map[string]any{{"name": "libx265", "ok": true}}},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	set := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "slots": 1}, {"family": "cpu", "slots": 0},
	}})
	if rec := patchWorkerAs(e, cookie, a.WorkerID, set); rec.Code != http.StatusOK {
		t.Fatalf("save the worker's encoders = %d %s", rec.Code, rec.Body)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job == nil || c.Job.Family != "qsv" {
		t.Fatalf("the first claim = %+v, want a job on qsv", c.Job)
	}
	if c := claimed(t, claimAs(t, e, a.Token)); c.Job != nil {
		t.Fatalf("the second claim gave job %s while qsv's one place was taken; want none", c.Job.ID)
	}
}

// TestHelloDropsAFamilyTheServerDoesNotKnow: a paired machine's list is its own words, so a family this build does
// not have is left out of the page rather than shown.
func TestHelloDropsAFamilyTheServerDoesNotKnow(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": "Intel Quick Sync", "status": "ok", "codecs": []map[string]any{}},
		{"family": "gpu9000", "label": "Something Else", "status": "ok", "codecs": []map[string]any{}},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	d := workerDetailOf(t, e, cookie, a.WorkerID)
	for _, enc := range d.Encoders {
		if enc.Family == "gpu9000" {
			t.Fatalf("the page lists a family this build does not know: %+v", d.Encoders)
		}
	}
	if len(d.Encoders) != 2 || d.Encoders[0].Family != "qsv" {
		t.Fatalf("the page's encoders = %+v, want qsv then the processor", d.Encoders)
	}
}

// TestHelloKeepsTheReportToWhatAPageReads: a paired machine's report is its own words, so a huge label, device name,
// reason or codec list is cut to a page-sized bound instead of stored and shown unbounded.
func TestHelloKeepsTheReportToWhatAPageReads(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	long := strings.Repeat("x", 5000)
	codecs := make([]map[string]any, 0, 40)
	for i := 0; i < 40; i++ {
		codecs = append(codecs, map[string]any{"name": strings.Repeat("c", 200) + strconv.Itoa(i), "ok": i%2 == 0})
	}
	body := mustJSON(t, map[string]any{"encoders": []map[string]any{
		{"family": "qsv", "label": long, "device": long, "status": "failing", "reason": long,
			"codecs": codecs},
	}})
	if rec := e.do(http.MethodPost, "/api/worker/v2/hello", body,
		map[string]string{"Authorization": "Bearer " + a.Token}, false); rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	d := workerDetailOf(t, e, cookie, a.WorkerID)
	qsv := d.Encoders[0]
	if qsv.Family != "qsv" {
		t.Fatalf("the first family = %q, want qsv", qsv.Family)
	}
	if len([]rune(qsv.Label)) > reportTextLimit {
		t.Errorf("label is %d characters, want at most %d", len([]rune(qsv.Label)), reportTextLimit)
	}
	if qsv.Device == nil || len([]rune(*qsv.Device)) > reportTextLimit {
		t.Errorf("device = %v, want at most %d characters", qsv.Device, reportTextLimit)
	}
	if qsv.Reason == nil || len([]rune(*qsv.Reason)) > reportTextLimit {
		t.Errorf("reason = %v, want at most %d characters", qsv.Reason, reportTextLimit)
	}
	if len(qsv.Codecs) != reportCodecsMax {
		t.Errorf("codecs = %d, want the list cut to %d", len(qsv.Codecs), reportCodecsMax)
	}
	for _, c := range qsv.Codecs {
		if len([]rune(c.Name)) > reportCodecLimit {
			t.Errorf("codec name is %d characters, want at most %d", len([]rune(c.Name)), reportCodecLimit)
			break
		}
	}
}
