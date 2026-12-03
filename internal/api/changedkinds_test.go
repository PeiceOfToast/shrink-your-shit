// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/jobs"
	"github.com/PeiceOfToast/shrink-your-shit/internal/library"
	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
	"github.com/PeiceOfToast/shrink-your-shit/internal/worker"
)

// streamingEnvServer serves an env over real HTTP with its global stream working: the stream needs the jobs deps
// even when the test is about something else.
func streamingEnvServer(t *testing.T, e *env) *httptest.Server {
	t.Helper()
	e.srv.Jobs(jobs.New(jobs.Options{DB: e.db, Bus: e.bus, Clock: e.clock.Now}),
		library.NewCatalog(e.db), flow.Open(e.db), e.bus, nil)
	return newEnvServer(t, e)
}

// changedFrame waits for one changed frame of kind, checks it carries no id line, and returns its data's id (nil
// for a frame about the whole page).
func changedFrame(t *testing.T, frames <-chan sseFrame, kind string) any {
	t.Helper()
	fr := nextEvent(t, frames, 5*time.Second, kind)
	if fr.id != "" {
		t.Fatalf("%s frame has id %q; a live frame carries none", kind, fr.id)
	}
	var data struct {
		ID any `json:"id"`
	}
	if err := json.Unmarshal([]byte(fr.data), &data); err != nil {
		t.Fatalf("%s data = %q: %v", kind, fr.data, err)
	}
	return data.ID
}

// collectChanged reads frames until one of each wanted kind arrived, in any order, and checks each names the id it
// is wanted to (nil for a frame about the whole page) and carries no id line.
func collectChanged(t *testing.T, frames <-chan sseFrame, want map[string]any) {
	t.Helper()
	seen := map[string]bool{}
	for len(seen) < len(want) {
		fr := nextWhere(t, frames, 5*time.Second, "a frame for one of the wanted kinds", func(fr sseFrame) bool {
			_, ok := want[fr.event]
			return ok
		})
		if seen[fr.event] {
			t.Fatalf("%s came twice; once is enough", fr.event)
		}
		if fr.id != "" {
			t.Fatalf("%s frame has id %q; a live frame carries none", fr.event, fr.id)
		}
		var data struct {
			ID any `json:"id"`
		}
		if err := json.Unmarshal([]byte(fr.data), &data); err != nil {
			t.Fatalf("%s data = %q: %v", fr.event, fr.data, err)
		}
		if data.ID != want[fr.event] {
			t.Fatalf("%s id = %v; want %v", fr.event, data.ID, want[fr.event])
		}
		seen[fr.event] = true
	}
}

// expectNoEvent fails when a frame of kind arrives within d. Other frames (a ping) are let through.
func expectNoEvent(t *testing.T, frames <-chan sseFrame, d time.Duration, kind string) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case fr, ok := <-frames:
			if !ok {
				t.Fatalf("the stream ended while waiting for %s", kind)
			}
			if fr.event == kind {
				t.Fatalf("unexpected %s frame within %v: %+v", kind, d, fr)
			}
		case <-deadline:
			return
		}
	}
}

// TestSettingsSaveSendsOneFramePerSection: a save sends one settings.changed per section it touched, naming the
// section, so only that section's page refetches (live-events-api.md v4).
func TestSettingsSaveSendsOneFramePerSection(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPatch, "/api/v2/settings",
		`{"general":{"serverName":"home"},"processing":{"lowSpaceGB":42},"logs":{"jobDays":7},"backupKeep":9}`,
		write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings save: %d %s", rec.Code, rec.Body)
	}
	want := map[string]bool{"general": false, "processing": false, "backup": false}
	for range want {
		id, _ := changedFrame(t, frames, "settings.changed").(string)
		if _, ok := want[id]; !ok {
			t.Fatalf("settings.changed id %q; want one of general, processing, backup", id)
		}
		if want[id] {
			t.Fatalf("settings.changed %q came twice; one per section", id)
		}
		want[id] = true
	}
	for id, seen := range want {
		if !seen {
			t.Errorf("no settings.changed for the %s section", id)
		}
	}
}

// TestAccessPasswordSaveSendsItsFrame: saving a password sends settings.changed "access" after the change commits,
// and a refused save sends nothing (the access page refetches only when there is something to see).
func TestAccessPasswordSaveSendsItsFrame(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPost, "/api/v2/access/password", `{"password":"short"}`,
		write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short password: %d %s; want 400", rec.Code, rec.Body)
	}
	expectNoEvent(t, frames, 300*time.Millisecond, "settings.changed")

	rec = e.do(http.MethodPost, "/api/v2/access/password", `{"password":"a-long-enough-password"}`,
		write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("password save: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "settings.changed").(string); id != "access" {
		t.Fatalf("settings.changed id = %q; want access", id)
	}
}

// startBackupStream is the env, cookie and stream the backup frame tests read.
func startBackupStream(t *testing.T, e *env, cookie *http.Cookie) <-chan sseFrame {
	t.Helper()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	t.Cleanup(func() { body.Close() })
	waitPing(t, frames)
	return frames
}

// TestBackupSaveSendsItsFrames: a manual backup sends settings.changed "backup" twice on the success path: once when
// the copy commits (the list gained one) and once when the prune is done (the list lost copies). Two frames let a page
// that finished its first refetch in between settle on the final list.
func TestBackupSaveSendsItsFrames(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	frames := startBackupStream(t, e, cookie)

	rec := e.do(http.MethodPost, "/api/v2/backups", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("backup: %d %s", rec.Code, rec.Body)
	}
	for i := 1; i <= 2; i++ {
		if id, _ := changedFrame(t, frames, "settings.changed").(string); id != "backup" {
			t.Fatalf("settings.changed %d id = %q; want backup", i, id)
		}
	}
	expectNoEvent(t, frames, 300*time.Millisecond, "settings.changed")
}

// TestBackupSaveKeepsItsFrameWhenThePruneFails: the prune runs after the copy is saved, so a failed prune answers 500
// but the frame for the saved backup has already gone out; only the second frame is lost.
func TestBackupSaveKeepsItsFrameWhenThePruneFails(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	frames := startBackupStream(t, e, cookie)
	e.srv.pruneErr = errors.New("the prune failed")
	defer func() { e.srv.pruneErr = nil }()

	rec := e.do(http.MethodPost, "/api/v2/backups", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("backup: %d %s; want 500", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "settings.changed").(string); id != "backup" {
		t.Fatalf("settings.changed id = %q; want the frame for the saved backup", id)
	}
	expectNoEvent(t, frames, 300*time.Millisecond, "settings.changed")
}

// TestWorkerPauseAndResumeSendWorkerFrames: a pause, a resume and a pause for all send worker.changed per worker,
// on this computer and on a paired machine alike.
func TestWorkerPauseAndResumeSendWorkerFrames(t *testing.T) {
	e := newEnv(t, false)
	e.pauser = worker.New(worker.Config{WorkerID: "local", DB: e.db})
	e.ready()
	cookie := e.setup()
	// The pairing frames land before the stream opens, so every worker.changed below is the button's own.
	a := pairWorker(t, e, cookie, "Den PC")
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	wantFrame := func(what, id string) {
		t.Helper()
		if got, _ := changedFrame(t, frames, "worker.changed").(string); got != id {
			t.Fatalf("%s sent worker.changed %q; want %s", what, got, id)
		}
	}

	if rec := e.do(http.MethodPost, "/api/v2/workers/local/pause", `{"finish":true}`, write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("pause: %d %s", rec.Code, rec.Body)
	}
	wantFrame("pause", "local")
	if rec := e.do(http.MethodPost, "/api/v2/workers/local/resume", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("resume: %d %s", rec.Code, rec.Body)
	}
	wantFrame("resume", "local")
	if rec := e.do(http.MethodPost, "/api/v2/workers/all/drain", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("drain all: %d %s", rec.Code, rec.Body)
	}
	// Pause for all moves this computer's row and the paired machine's.
	got := map[string]bool{}
	for range 2 {
		if id, _ := changedFrame(t, frames, "worker.changed").(string); id != "local" && id != a.WorkerID {
			t.Fatalf("pause for all sent worker.changed %q; want local or %s", id, a.WorkerID)
		} else {
			got[id] = true
		}
	}
	if !got["local"] || !got[a.WorkerID] {
		t.Fatalf("pause for all sent %v; want both workers' rows", got)
	}

	row := "/api/v2/workers/" + a.WorkerID
	if rec := e.do(http.MethodPost, row+"/pause", `{"finish":true}`, write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("remote pause: %d %s", rec.Code, rec.Body)
	}
	wantFrame("remote pause", a.WorkerID)
	if rec := e.do(http.MethodPost, row+"/resume", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("remote resume: %d %s", rec.Code, rec.Body)
	}
	wantFrame("remote resume", a.WorkerID)
	if rec := e.do(http.MethodPost, row+"/pause", `{"finish":false}`, write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("remote stop now: %d %s", rec.Code, rec.Body)
	}
	wantFrame("remote stop now", a.WorkerID)
}

// TestAStaleWorkerHelloStillSaysItIsOnline: a hello from an old worker is refused (426), but it is still the machine
// saying it is there: the presence loop sends worker.changed when it crosses online, so the Workers page refetches
// the row (live-events-api.md v4; remote workers #1030).
func TestAStaleWorkerHelloStillSaysItIsOnline(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	ctx := context.Background()
	offline := map[string]bool{}
	e.srv.lookAtPresence(ctx, offline) // the first look records it offline and says nothing

	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "0.9; api=0",
	}, false)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("an old worker's hello = %d %s; want 426", rec.Code, rec.Body)
	}
	e.srv.lookAtPresence(ctx, offline)
	if id, _ := changedFrame(t, frames, "worker.changed").(string); id != a.WorkerID {
		t.Fatalf("the stale machine showing up sent worker.changed %q; want %s", id, a.WorkerID)
	}
}

// TestWorkflowWritesSendFrames: every workflow write — create, publish, the guided save, duplicate, delete, import
// and restore — sends workflow.changed naming the workflow (live-events-api.md v4).
func TestWorkflowWritesSendFrames(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPost, "/api/v2/workflows",
		mustJSON(t, map[string]any{"name": "Holidays", "flow": apiFlow(t, "Holidays", 3)}),
		write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var made struct {
		ID string `json:"id"`
	}
	decodeInto(t, rec, &made)
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != made.ID {
		t.Fatalf("create sent workflow.changed %q; want %s", id, made.ID)
	}

	if rec := e.do(http.MethodPost, "/api/v2/workflows/"+made.ID+"/publish", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != made.ID {
		t.Fatalf("publish sent workflow.changed %q; want %s", id, made.ID)
	}

	rec = e.do(http.MethodPost, "/api/v2/workflows/"+made.ID+"/duplicate", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}
	var copied struct {
		ID string `json:"id"`
	}
	decodeInto(t, rec, &copied)
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != copied.ID {
		t.Fatalf("duplicate sent workflow.changed %q; want the copy %s", id, copied.ID)
	}

	if rec := e.do(http.MethodDelete, "/api/v2/workflows/"+copied.ID, "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != copied.ID {
		t.Fatalf("delete sent workflow.changed %q; want the deleted %s", id, copied.ID)
	}

	// The file import makes a new workflow, and says so.
	f := apiFlow(t, "From a file", 3)
	filed := mustJSON(t, workflowFileJSON{Format: workflowFileFormat, FormatVersion: workflowFileVersion,
		AppVersion: "test", Flow: &f})
	rec = e.do(http.MethodPost, "/api/v2/workflows/import", filed, write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var imported workflowImportedJSON
	decodeInto(t, rec, &imported)
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != imported.ID {
		t.Fatalf("import sent workflow.changed %q; want the new %s", id, imported.ID)
	}

	// Restoring revision 1 makes a new revision, so the workflow changed too.
	if rec := e.do(http.MethodPost, "/api/v2/workflows/"+made.ID+"/revisions/1/restore", "", write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != made.ID {
		t.Fatalf("restore sent workflow.changed %q; want %s", id, made.ID)
	}

	// The guided page's save writes a draft revision, so the workflow changed as well.
	if rec := e.do(http.MethodPut, "/api/v2/workflows/"+made.ID+"/answers",
		mustJSON(t, map[string]any{"answers": guidedBuildable(5)}), write(withSession(cookie)), false); rec.Code != http.StatusOK {
		t.Fatalf("guided save: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "workflow.changed").(string); id != made.ID {
		t.Fatalf("guided save sent workflow.changed %q; want %s", id, made.ID)
	}
}

// TestNotifyTargetWritesSendFrames: a target's add and remove send notify.changed for the target and
// settings.changed notifications for the section (live-events-api.md v4).
func TestNotifyTargetWritesSendFrames(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPost, "/api/v2/notifications/targets",
		mustJSON(t, map[string]any{"kind": "discord", "url": "https://discord.com/api/webhooks/1234/tok3n"}),
		write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target: %d %s", rec.Code, rec.Body)
	}
	var target struct {
		ID string `json:"id"`
	}
	decodeInto(t, rec, &target)
	collectChanged(t, frames, map[string]any{"notify.changed": target.ID, "settings.changed": "notifications"})

	if rec := e.do(http.MethodDelete, "/api/v2/notifications/targets/"+target.ID, "", write(withSession(cookie)), false); rec.Code != http.StatusNoContent {
		t.Fatalf("delete target: %d %s", rec.Code, rec.Body)
	}
	collectChanged(t, frames, map[string]any{"notify.changed": target.ID, "settings.changed": "notifications"})
}

// TestShareWritesSendTheSharesFrame: a share's add and remove send settings.changed shares.
func TestShareWritesSendTheSharesFrame(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPost, "/api/v2/shares",
		mustJSON(t, map[string]any{"address": "//nas/media", "username": "viewer", "password": "pw-1234-5678"}),
		write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add share: %d %s", rec.Code, rec.Body)
	}
	var made struct {
		ID string `json:"id"`
	}
	decodeInto(t, rec, &made)
	if id, _ := changedFrame(t, frames, "settings.changed").(string); id != "shares" {
		t.Fatalf("add sent settings.changed %q; want shares", id)
	}

	if rec := e.do(http.MethodDelete, "/api/v2/shares/"+made.ID, "", write(shareHeaders(cookie)), false); rec.Code != http.StatusNoContent {
		t.Fatalf("delete share: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "settings.changed").(string); id != "shares" {
		t.Fatalf("delete sent settings.changed %q; want shares", id)
	}
}

// TestRestoreSendsThePutBackFrames: restoring a trashed original's job shows the put-back as job.state carrying
// the job and its library, then trash.changed and summary for the pages around it (live-events-api.md v4.1).
func TestRestoreSendsThePutBackFrames(t *testing.T) {
	f := newJobsFixture(t)
	e := f.e
	_, _, id := replacedFixtureFor(t, e, false, f.done)
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamServer(t, f)
	frames, body := openStream(t, ts, f.cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	rec := e.do(http.MethodPost, fmt.Sprintf("/api/v2/trash/%d/restore", id), "",
		write(map[string]string{"Cookie": f.cookie.String()}), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	// The three frames arrive in any order: the stored line is caught up from the log, and the two changed frames
	// come straight from the bus.
	var stored *sseFrame
	seen := map[string]bool{}
	for !seen["job.state"] || !seen["trash.changed"] || !seen["summary"] {
		fr := nextWhere(t, frames, 5*time.Second, "a frame from the restore", func(fr sseFrame) bool {
			switch fr.event {
			case "job.state":
				return strings.Contains(fr.data, `"source":"safety"`)
			case "trash.changed", "summary":
				return true
			}
			return false
		})
		seen[fr.event] = true
		if fr.event == "job.state" {
			fr := fr
			stored = &fr
			continue
		}
		if fr.id != "" {
			t.Fatalf("%s frame has id %q; a live frame carries none", fr.event, fr.id)
		}
		var data struct {
			ID any `json:"id"`
		}
		if err := json.Unmarshal([]byte(fr.data), &data); err != nil || data.ID != nil {
			t.Fatalf("%s data = %q; want {\"id\":null}", fr.event, fr.data)
		}
	}
	// The job.state line is the stored restore: it keeps its row id and carries the job and its library.
	if stored.id == "" {
		t.Fatal("job.state from the stored restore has no id line; a stored kind keeps its row id")
	}
	var data struct {
		JobID     string `json:"jobId"`
		LibraryID string `json:"libraryId"`
	}
	if err := json.Unmarshal([]byte(stored.data), &data); err != nil {
		t.Fatalf("job.state data = %q: %v", stored.data, err)
	}
	if data.JobID != strconv.FormatInt(f.done, 10) || data.LibraryID != "1" {
		t.Fatalf("job.state = %+v; want job %d in library 1", data, f.done)
	}
}

// TestLookAtPresenceSendsOnlyOnACrossing: the first look records where a paired machine stands without a frame,
// and a look that crosses between online and offline sends worker.changed (live-events-api.md v4).
func TestLookAtPresenceSendsOnlyOnACrossing(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	ctx := context.Background()
	offline := map[string]bool{}
	// The machine has never said hello: the first look records it offline and says nothing.
	e.srv.lookAtPresence(ctx, offline)
	expectNoEvent(t, frames, 200*time.Millisecond, "worker.changed")

	// Its hello makes it online; the next look crosses and sends the frame.
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "1.2; api=1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello: %d %s", rec.Code, rec.Body)
	}
	e.srv.lookAtPresence(ctx, offline)
	if id, _ := changedFrame(t, frames, "worker.changed").(string); id != a.WorkerID {
		t.Fatalf("going online sent worker.changed %q; want %s", id, a.WorkerID)
	}
	// Nothing moved since: no frame.
	e.srv.lookAtPresence(ctx, offline)
	expectNoEvent(t, frames, 200*time.Millisecond, "worker.changed")

	// A minute without a hello crosses back to offline, and that is a frame too.
	e.clock.Advance(remote.OfflineAfter + time.Second)
	e.srv.lookAtPresence(ctx, offline)
	if id, _ := changedFrame(t, frames, "worker.changed").(string); id != a.WorkerID {
		t.Fatalf("going offline sent worker.changed %q; want %s", id, a.WorkerID)
	}
}

// TestLookAtPresenceKeepsTheLastStateWhenTheReadFails: a failed last-hello read says nothing about a machine — the
// loop keeps the state it last knew and sends no frame, rather than reading the error as a crossing online.
func TestLookAtPresenceKeepsTheLastStateWhenTheReadFails(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	// It has never said hello, so the first look records it offline without a frame.
	ctx := context.Background()
	offline := map[string]bool{}
	e.srv.lookAtPresence(ctx, offline)
	if !offline[a.WorkerID] {
		t.Fatalf("the last state after the first look = %v; want the machine offline", offline)
	}
	expectNoEvent(t, frames, 200*time.Millisecond, "worker.changed")

	// Its last hello is now unreadable. Read as "online", that error would look like a crossing back
	// online; it must change neither the loop's state nor the stream.
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE workers SET last_seen = 'not-a-time' WHERE id = ?`, a.WorkerID)
		return err
	}); err != nil {
		t.Fatalf("break the last-hello read: %v", err)
	}
	e.srv.lookAtPresence(ctx, offline)
	expectNoEvent(t, frames, 200*time.Millisecond, "worker.changed")
	if !offline[a.WorkerID] {
		t.Fatalf("the last state after a failed read = %v; want it kept at offline", offline)
	}
}

// TestPairingWritesSendFrames: a request arriving, being allowed and being denied each send pairing.changed naming
// the request; Allow also sends worker.changed for the new worker, and Deny sends no worker frame.
func TestPairingWritesSendFrames(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.pingEvery = 20 * time.Millisecond
	ts := streamingEnvServer(t, e)
	frames, body := openStream(t, ts, cookie.String(), "/api/v2/events", "")
	defer body.Close()
	waitPing(t, frames)

	// The joining machine's POST /api/worker/v2/join is a request arriving.
	p := createPairing(t, e, cookie)
	j := joinAs(t, e, p.Code, "Den PC")
	if id, _ := changedFrame(t, frames, "pairing.changed").(string); id != j.ID {
		t.Fatalf("arrival sent pairing.changed %q; want %s", id, j.ID)
	}

	// Allow answers the request and adds the worker: both lists change.
	row := allowRequest(t, e, cookie, j.ID)
	collectChanged(t, frames, map[string]any{"pairing.changed": j.ID, "worker.changed": row.ID})

	// Deny answers a second machine's request: the pairing list alone changes, since no worker joined.
	p2 := createPairing(t, e, cookie)
	j2 := joinAs(t, e, p2.Code, "Other PC")
	if id, _ := changedFrame(t, frames, "pairing.changed").(string); id != j2.ID {
		t.Fatalf("second arrival sent pairing.changed %q; want %s", id, j2.ID)
	}
	if rec := e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j2.ID+"/deny", "", write(withSession(cookie)), false); rec.Code != http.StatusNoContent {
		t.Fatalf("deny: %d %s", rec.Code, rec.Body)
	}
	if id, _ := changedFrame(t, frames, "pairing.changed").(string); id != j2.ID {
		t.Fatalf("deny sent pairing.changed %q; want %s", id, j2.ID)
	}
	expectNoEvent(t, frames, 200*time.Millisecond, "worker.changed")
}
