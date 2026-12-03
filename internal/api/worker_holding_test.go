// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// Why a paired machine takes no work (page 10): it rides every hello, so the server always has the latest reason,
// and it clears as soon as the machine sends none. The words are a worker's, so the server keeps only a known
// code and a sentence a page may show.

// sayHolding is a paired worker's hello whose body carries the reason it takes no work.
func sayHolding(t *testing.T, e *env, token, body string) {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", body, workerAuth(token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello %s = %d %s", body, rec.Code, rec.Body)
	}
}

func TestAPairedMachinesReasonForTakingNoWork(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")

	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a machine that has said nothing = %+v; want holdingBack null", row)
	}

	message := "Not taking work: 1.2 GB free on /data/work, below the 2.1 GB it keeps free."
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	row := findWorker(t, e, cookie, a.WorkerID)
	if row == nil || row.HoldingBack == nil || row.HoldingBack.Code != "low_disk" || row.HoldingBack.Message != message {
		t.Fatalf("the row while short of room = %+v; want low_disk with its sentence", row)
	}
	// Its own page carries it too.
	rec := e.do(http.MethodGet, "/api/v2/workers/"+a.WorkerID, "", withSession(cookie), false)
	var detail workerDetailJSON
	decodeInto(t, rec, &detail)
	if detail.HoldingBack == nil || detail.HoldingBack.Message != message {
		t.Fatalf("the machine's page = %+v; want the reason", detail.HoldingBack)
	}

	// Only a known code is kept, and the sentence is cleaned at the trust boundary: control characters go, and it
	// is capped at 200 characters. An unknown code is dropped, and the row falls back to the server's own reason:
	// the machine has no library yet.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "something_else", "message": "not for a page"},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries || row.HoldingBack.Message != noLibrariesMessage {
		t.Fatalf("an unknown code = %+v; want the no_libraries reason", row)
	}

	// A machine without ffmpeg or ffprobe says so the same way, and that code is kept.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "missing_tool", "message": "Not taking work: ffprobe not found."},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != "missing_tool" || row.HoldingBack.Message != "Not taking work: ffprobe not found." {
		t.Fatalf("a machine without a tool = %+v; want missing_tool", row)
	}
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": "\x1b[31mnot\nfor\ta page: " + strings.Repeat("a", 300)},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Message != "[31mnotfora page: "+strings.Repeat("a", 182) {
		t.Fatalf("a worker's own words on its row = %+v; want controls gone and 200 characters", row)
	}

	// A hello with no reason clears it, and so does going offline: the page shows what is true now.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	sayHolding(t, e, a.Token, "")
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries {
		t.Fatalf("after a hello with no reason = %+v; want the machine's own reason gone and no_libraries left", row)
	}
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	e.clock.Advance(remote.OfflineAfter + time.Second)
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.State != "offline" || row.HoldingBack != nil {
		t.Fatalf("an offline machine = %+v; want offline with holdingBack null", row)
	}
}

// TestAPairedMachineWithNoLibrariesSaysSo: a paired machine takes work only from the libraries on its own list, so
// one with none takes nothing. Its row says so rather than leaving a person to guess; a library on the list, a pause
// or a reason from the machine itself each takes that sentence away.
func TestAPairedMachineWithNoLibrariesSaysSo(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")

	// Allowed but never heard from: offline keeps holdingBack null, as before.
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.State != "offline" || row.HoldingBack != nil {
		t.Fatalf("a machine that is offline = %+v; want holdingBack null", row)
	}

	sayHolding(t, e, a.Token, "")
	row := findWorker(t, e, cookie, a.WorkerID)
	if row == nil || row.State == "offline" || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries || row.HoldingBack.Message != noLibrariesMessage {
		t.Fatalf("an online machine with no libraries = %+v; want no_libraries", row)
	}
	// Its own page carries it too.
	var detail workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/"+a.WorkerID, &detail)
	if detail.HoldingBack == nil || detail.HoldingBack.Code != holdingNoLibraries {
		t.Fatalf("the machine's page = %+v; want no_libraries", detail.HoldingBack)
	}
	// This computer takes every library, so it never holds back.
	if local := findWorker(t, e, cookie, "local"); local == nil || local.HoldingBack != nil {
		t.Fatalf("this computer's worker = %+v; want holdingBack null", local)
	}

	// A paused worker already says why, so no_libraries does not also appear; resuming restores it.
	rec := e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/pause", `{"finish":true}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || !row.Paused || row.HoldingBack != nil {
		t.Fatalf("a paused machine with no libraries = %+v; want paused with holdingBack null", row)
	}
	rec = e.do(http.MethodPost, "/api/v2/workers/"+a.WorkerID+"/resume", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.Paused || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries {
		t.Fatalf("a resumed machine with no libraries = %+v; want no_libraries", row)
	}

	// A reason from the machine's own hello wins over no_libraries, and a hello with none gives it back.
	message := "Not taking work: 1.2 GB free on /data/work, below the 2.1 GB it keeps free."
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": "low_disk", "message": message},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != "low_disk" || row.HoldingBack.Message != message {
		t.Fatalf("a machine short of room = %+v; want its own low_disk over no_libraries", row)
	}
	sayHolding(t, e, a.Token, "")
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries {
		t.Fatalf("after a hello with no reason = %+v; want no_libraries", row)
	}

	// Offline keeps it null; a new hello brings it back.
	e.clock.Advance(remote.OfflineAfter + time.Second)
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.State != "offline" || row.HoldingBack != nil {
		t.Fatalf("a machine gone offline = %+v; want offline with holdingBack null", row)
	}
	sayHolding(t, e, a.Token, "")

	// A library with a folder on its list is work it can take only once its folder test passed: until then the row
	// says so, with the code for libraries that are all unusable rather than the one for an empty list.
	lib := addTestLibrary(t, e, "Movies")
	movies := libraryEntry(strconv.FormatInt(lib.ID, 10), "/mnt/movies", "read")
	rec = patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{movies}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save the libraries = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoUsableLibraries || row.HoldingBack.Message != noUsableLibrariesMessage {
		t.Fatalf("a machine whose library has not passed its test = %+v; want no_usable_libraries", row)
	}

	// Its test passes: the reason goes.
	if rec := startPathTest(e, cookie, a.WorkerID, lib.ID); rec.Code != http.StatusOK {
		t.Fatalf("start the folder test = %d %s", rec.Code, rec.Body)
	}
	hello := sayHello(t, e, a.Token)
	if len(hello.PathTests) != 1 {
		t.Fatalf("the hello's folder tests = %+v; want one", hello.PathTests)
	}
	if rec := reportPathTest(e, a.Token, hello.PathTests[0].ID, true, ""); rec.Code != http.StatusOK {
		t.Fatalf("pass the folder test = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a machine whose library passed = %+v; want holdingBack null", row)
	}

	// These two codes are the server's own. A hello claiming either is dropped even while the server's read says the
	// machine takes work, so a worker cannot put a reason on its row that the server did not find.
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": holdingNoLibraries, "message": "Not taking work: a worker's own words."},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a hello claiming no_libraries = %+v; want holdingBack null", row)
	}
	sayHolding(t, e, a.Token, mustJSON(t, map[string]any{
		"holdingBack": map[string]string{"code": holdingNoUsableLibraries, "message": "Not taking work: a worker's own words."},
	}))
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a hello claiming no_usable_libraries = %+v; want holdingBack null", row)
	}

	// A test that fails takes the work away again, with the same sentence.
	if rec := startPathTest(e, cookie, a.WorkerID, lib.ID); rec.Code != http.StatusOK {
		t.Fatalf("start the folder test again = %d %s", rec.Code, rec.Body)
	}
	hello = sayHello(t, e, a.Token)
	if len(hello.PathTests) != 1 {
		t.Fatalf("the second hello's folder tests = %+v; want one", hello.PathTests)
	}
	if rec := reportPathTest(e, a.Token, hello.PathTests[0].ID, false, "This worker can't open /mnt/movies."); rec.Code != http.StatusOK {
		t.Fatalf("fail the folder test = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoUsableLibraries {
		t.Fatalf("a machine whose library test failed = %+v; want no_usable_libraries", row)
	}

	// A library that comes over the wire has no folder test to pass, so the machine can take its work now.
	incoming := addTestLibrary(t, e, "Incoming")
	rec = patchWorkerAs(e, cookie, a.WorkerID, mustJSON(t, map[string]any{"libraries": []map[string]string{
		libraryEntry(strconv.FormatInt(incoming.ID, 10), "", "read"),
	}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save the transfer library = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack != nil {
		t.Fatalf("a machine with a library that comes over the wire = %+v; want holdingBack null", row)
	}

	// Removing that library leaves the worker's mapping row behind (worker_libraries has no foreign key), but the
	// list the claim reads joins libraries, so the row is not a library the machine takes: the page says
	// no_libraries again rather than claiming work it cannot take.
	rec = e.do(http.MethodDelete, "/api/v2/libraries/"+strconv.FormatInt(incoming.ID, 10), "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove the library = %d %s", rec.Code, rec.Body)
	}
	if row := findWorker(t, e, cookie, a.WorkerID); row == nil || row.HoldingBack == nil ||
		row.HoldingBack.Code != holdingNoLibraries || row.HoldingBack.Message != noLibrariesMessage {
		t.Fatalf("a machine whose only library was removed = %+v; want no_libraries", row)
	}
}
