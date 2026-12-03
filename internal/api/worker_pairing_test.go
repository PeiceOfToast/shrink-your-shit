// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// joinHeader is the api level a joining worker sends: the one this server speaks.
func joinHeader() map[string]string {
	return map[string]string{"X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}
}

// doFrom is e.do from another address, optionally over TLS.
func doFrom(e *env, from, method, path, body string, headers map[string]string, secure bool) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = from
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if secure {
		req.TLS = &tls.ConnectionState{}
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

// createPairing is the page's Add worker, and the code and command it shows.
func createPairing(t *testing.T, e *env, cookie *http.Cookie) pairingJSON {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v2/workers/pairings", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("create pairing = %d %s", rec.Code, rec.Body)
	}
	var p pairingJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// joinAs runs the command's code on another machine, as the client does.
func joinAs(t *testing.T, e *env, code, name string) joinWireJSON {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/worker/v2/join",
		mustJSON(t, map[string]string{"code": code, "name": name}),
		map[string]string{"X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join = %d %s", rec.Code, rec.Body)
	}
	var j joinWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	return j
}

// allowRequest is the person's Allow; it answers the new worker's row.
func allowRequest(t *testing.T, e *env, cookie *http.Cookie, id string) workerJSON {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v2/workers/join-requests/"+id+"/allow", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow = %d %s", rec.Code, rec.Body)
	}
	var row workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// collectedToken polls the wire until the request is allowed and takes the token, as the client does.
func collectedToken(t *testing.T, e *env, j joinWireJSON) joinStateWireJSON {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/worker/v2/join/"+j.ID, "",
		map[string]string{"X-SYP-Join": j.Secret, "X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("poll = %d %s", rec.Code, rec.Body)
	}
	var a joinStateWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// pairWorker takes another machine all the way to allowed and back with its token.
func pairWorker(t *testing.T, e *env, cookie *http.Cookie, name string) joinStateWireJSON {
	t.Helper()
	p := createPairing(t, e, cookie)
	j := joinAs(t, e, p.Code, name)
	allowRequest(t, e, cookie, j.ID)
	a := collectedToken(t, e, j)
	if a.State != "allowed" || a.Token == "" {
		t.Fatalf("poll after allow = %+v", a)
	}
	return a
}

// findWorker is the list row with id, or nil.
func findWorker(t *testing.T, e *env, cookie *http.Cookie, id string) *workerJSON {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/workers", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("workers = %d %s", rec.Code, rec.Body)
	}
	var list []workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

// TestPairingEndToEnd is page 10's whole Add worker walk: a code and its command, the other machine
// joining, Allow, the worker listed online while it says hello, offline a minute after it stops, and
// Remove once it is offline. The goldens are the Pairing and JoinRequest shapes and the Worker and
// status-only answers the page reads (page 10 "Data and API").
func TestPairingEndToEnd(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	// The page makes a code: ten minutes, the command for the other machine, plain HTTP on the LAN.
	rec := e.do(http.MethodPost, "/api/v2/workers/pairings", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("create pairing = %d %s", rec.Code, rec.Body)
	}
	var p pairingJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Code == "" || p.ID == "" {
		t.Fatalf("pairing = %+v", p)
	}
	wantExpiry := e.clock.Now().Add(remote.PairingTTL).UTC().Format(time.RFC3339)
	if p.ExpiresAt != wantExpiry {
		t.Fatalf("expiresAt = %q, want %q", p.ExpiresAt, wantExpiry)
	}
	if p.Command != remote.JoinCommand("192.168.1.10:8484", p.Code) {
		t.Fatalf("command = %q", p.Command)
	}
	if !p.PlainHTTP {
		t.Fatal("a plain HTTP request must say the code travels unencrypted")
	}
	// The words the page prints are the words the worker parses: a pasted command works.
	words := strings.Fields(p.Command)
	if len(words) != 5 || words[0] != "syp" || words[1] != "worker" {
		t.Fatalf("command = %q", p.Command)
	}
	if address, code, _, err := remote.ParseJoinArgs(words[2:]); err != nil || address != "192.168.1.10:8484" || code != p.Code {
		t.Fatalf("the page's command parses as %q, %q, %v", address, code, err)
	}
	writeGolden(t, "worker-pairing", "Pairing", http.MethodPost, "/api/v2/workers/pairings", rec, p.ID, p.Code)

	// The other machine runs it: its request waits for the person.
	rec = e.do(http.MethodPost, "/api/worker/v2/join",
		mustJSON(t, map[string]string{"code": p.Code, "name": "Den PC"}),
		map[string]string{"X-SYP-Worker": "1.2; api=1"}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join = %d %s", rec.Code, rec.Body)
	}
	var j joinWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if j.ID == "" || j.Secret == "" {
		t.Fatalf("join answer = %+v", j)
	}

	// The page lists it, and its wait on the pairing answers at once because the request is waiting.
	rec = e.do(http.MethodGet, "/api/v2/workers/join-requests", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join requests = %d %s", rec.Code, rec.Body)
	}
	var waiting []joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &waiting); err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0].ID != j.ID || waiting[0].Name != "Den PC" || waiting[0].Address != "10.0.0.1" {
		t.Fatalf("waiting requests = %+v", waiting)
	}
	writeGolden(t, "worker-join-requests", "JoinRequest[]", http.MethodGet, "/api/v2/workers/join-requests", rec, j.ID)

	rec = e.do(http.MethodGet, "/api/v2/workers/pairings/"+p.ID+"/join-request", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("wait = %d %s", rec.Code, rec.Body)
	}
	var waited joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &waited); err != nil || waited.ID != j.ID {
		t.Fatalf("the wait answered %s (%v)", rec.Body, err)
	}

	// Allow makes the worker; it is offline until its first hello.
	rec = e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j.ID+"/allow", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow = %d %s", rec.Code, rec.Body)
	}
	var row workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.Name != "Worker-001" || row.Hostname != "Den PC" || row.Local || row.Address != "10.0.0.1" || row.State != "offline" || row.Since != nil {
		t.Fatalf("allowed row = %+v", row)
	}
	writeGolden(t, "worker-allow", "Worker", http.MethodPost, "/api/v2/workers/join-requests/{id}/allow", rec, row.ID)

	// The machine's poll collects its token, and its hello makes it online.
	a := collectedToken(t, e, j)
	if a.State != "allowed" || a.WorkerID != row.ID || a.Name != "Worker-001" || a.Token == "" || a.API != remote.Protocol {
		t.Fatalf("the allowed answer = %+v", a)
	}
	helloAt := e.clock.Now().UTC().Format(time.RFC3339)
	rec = e.do(http.MethodPost, "/api/worker/v2/hello", "", map[string]string{
		"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "1.2; api=1",
	}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	var hello helloWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &hello); err != nil {
		t.Fatal(err)
	}
	if hello.WorkerID != row.ID || hello.Name != "Worker-001" ||
		hello.HeartbeatSeconds != int(remote.HeartbeatEvery.Seconds()) ||
		hello.OfflineAfterSeconds != int(remote.OfflineAfter.Seconds()) {
		t.Fatalf("hello answer = %+v", hello)
	}

	// The machine takes work only from the libraries on its list, and it has none yet: its row says so, and a
	// contract golden pins that non-null holdingBack (page 10). A reason from its hello wins over it, below.
	rec = e.do(http.MethodGet, "/api/v2/workers/"+row.ID, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("a machine with no libraries = %d %s", rec.Code, rec.Body)
	}
	var noLibraries workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &noLibraries); err != nil {
		t.Fatal(err)
	}
	if noLibraries.HoldingBack == nil || noLibraries.HoldingBack.Code != holdingNoLibraries ||
		noLibraries.HoldingBack.Message != noLibrariesMessage {
		t.Fatalf("a machine with no libraries = %+v; want no_libraries", noLibraries.HoldingBack)
	}
	writeGolden(t, "worker-no-libraries", "WorkerDetail", http.MethodGet, "/api/v2/workers/{id}", rec, row.ID)

	// A heartbeat can say why the machine takes no work: its own row carries it, and a contract golden pins the
	// non-null holdingBack the wire sends (page 10).
	rec = e.do(http.MethodPost, "/api/worker/v2/hello",
		mustJSON(t, map[string]any{"holdingBack": map[string]string{"code": "low_disk", "message": "The jobs disk is nearly full."}}),
		map[string]string{"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "1.2; api=1"}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello with holdingBack = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/"+row.ID, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("the worker's own row = %d %s", rec.Code, rec.Body)
	}
	var held workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &held); err != nil {
		t.Fatal(err)
	}
	if held.HoldingBack == nil || held.HoldingBack.Code != "low_disk" || held.HoldingBack.Message != "The jobs disk is nearly full." {
		t.Fatalf("the worker's row holdingBack = %+v", held.HoldingBack)
	}
	writeGolden(t, "worker-holding", "WorkerDetail", http.MethodGet, "/api/v2/workers/{id}", rec, row.ID)

	// A machine that cannot start a tool says so the same way. The code is a contract change, so a golden pins it
	// beside low_disk's.
	rec = e.do(http.MethodPost, "/api/worker/v2/hello",
		mustJSON(t, map[string]any{"holdingBack": map[string]string{"code": "missing_tool", "message": "Not taking work: ffprobe not found."}}),
		map[string]string{"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "1.2; api=1"}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello with a missing tool = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/"+row.ID, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("the worker's row = %d %s", rec.Code, rec.Body)
	}
	var noTool workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &noTool); err != nil {
		t.Fatal(err)
	}
	if noTool.HoldingBack == nil || noTool.HoldingBack.Code != "missing_tool" ||
		noTool.HoldingBack.Message != "Not taking work: ffprobe not found." {
		t.Fatalf("the worker's row holdingBack = %+v; want missing_tool", noTool.HoldingBack)
	}
	writeGolden(t, "worker-missing-tool", "WorkerDetail", http.MethodGet, "/api/v2/workers/{id}", rec, row.ID)
	// A library on the machine's list that has not passed its folder test is not work it can take either: its row
	// says so with the code for that, and a second golden pins it (page 10).
	movies := addTestLibrary(t, e, "Movies")
	rec = e.do(http.MethodPatch, "/api/v2/workers/"+row.ID,
		mustJSON(t, map[string]any{"libraries": []map[string]string{
			libraryEntry(strconv.FormatInt(movies.ID, 10), "/mnt/movies", "read"),
		}}), write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("save the libraries = %d %s", rec.Code, rec.Body)
	}
	// The machine's own reason from above (missing_tool) would win still, so a hello with none lets the library reason show.
	rec = e.do(http.MethodPost, "/api/worker/v2/hello", "",
		map[string]string{"Authorization": "Bearer " + a.Token, "X-SYP-Worker": "1.2; api=1"}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello with no reason = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/"+row.ID, "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("a machine whose library has not passed its test = %d %s", rec.Code, rec.Body)
	}
	var noUsable workerJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &noUsable); err != nil {
		t.Fatal(err)
	}
	if noUsable.HoldingBack == nil || noUsable.HoldingBack.Code != holdingNoUsableLibraries ||
		noUsable.HoldingBack.Message != noUsableLibrariesMessage {
		t.Fatalf("a machine whose library has not passed its test = %+v; want no_usable_libraries", noUsable.HoldingBack)
	}
	writeGolden(t, "worker-no-usable-libraries", "WorkerDetail", http.MethodGet, "/api/v2/workers/{id}", rec,
		row.ID, movies.Path)

	// While it says hello the row is idle, and this computer's own worker is never offline.
	list := findWorker(t, e, cookie, row.ID)
	if list == nil || list.State != "idle" || list.Since != nil {
		t.Fatalf("worker while heartbeating = %+v", list)
	}
	local := findWorker(t, e, cookie, "local")
	if local == nil || local.State != "idle" {
		t.Fatalf("this computer while a remote is paired = %+v", local)
	}

	// Remove is refused while it is online.
	rec = e.do(http.MethodDelete, "/api/v2/workers/"+row.ID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("remove online = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "online" {
		t.Fatalf("remove online code = %q", code)
	}

	// A minute without a hello makes it offline, with the time it was last heard from.
	e.clock.Advance(remote.OfflineAfter + time.Second)
	list = findWorker(t, e, cookie, row.ID)
	if list == nil || list.State != "offline" || list.Since == nil || *list.Since != helloAt {
		t.Fatalf("worker after the offline wait = %+v", list)
	}

	// Offline, Remove forgets it.
	rec = e.do(http.MethodDelete, "/api/v2/workers/"+row.ID, "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove offline = %d %s", rec.Code, rec.Body)
	}
	writeGolden(t, "worker-remove", "none", http.MethodDelete, "/api/v2/workers/{id}", rec)
	if gone := findWorker(t, e, cookie, row.ID); gone != nil {
		t.Fatalf("the removed worker is still listed: %+v", gone)
	}
	// Its token is gone with it.
	rec = e.do(http.MethodPost, "/api/worker/v2/hello", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("hello after remove = %d %s", rec.Code, rec.Body)
	}
}

// TestDenyEndsTheJoin: Deny answers 204, the machine's poll learns it was denied, and the request
// cannot then be allowed.
func TestDenyEndsTheJoin(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	p := createPairing(t, e, cookie)
	j := joinAs(t, e, p.Code, "Den PC")

	rec := e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j.ID+"/deny", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("deny = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/worker/v2/join/"+j.ID, "", map[string]string{"X-SYP-Join": j.Secret, "X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("poll after deny = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_denied" {
		t.Fatalf("poll after deny code = %q", code)
	}
	rec = e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j.ID+"/allow", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("allow after deny = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_request_answered" {
		t.Fatalf("allow after deny code = %q", code)
	}
	// No worker was made.
	rec = e.do(http.MethodGet, "/api/v2/workers", "", withSession(cookie), false)
	if strings.Count(rec.Body.String(), `"local":false`) != 0 {
		t.Fatalf("a denied join made a worker: %s", rec.Body)
	}
}

// TestPairingRefusals: a wrong code is refused only after the wait, an address that keeps guessing
// is blocked, the block is one address only, and a code that runs out is refused like a wrong one.
func TestPairingRefusals(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	joinWrong := func(from, code string, secure bool) *httptest.ResponseRecorder {
		return doFrom(e, from, http.MethodPost, "/api/worker/v2/join",
			mustJSON(t, map[string]string{"code": code, "name": "Den PC"}),
			map[string]string{"X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, secure)
	}

	// A wrong code answers the same sentence an expired one gets, after the failure wait.
	rec := joinWrong(lanAddr, "dead-beef", false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong code = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_refused" {
		t.Fatalf("wrong code code = %q", code)
	}
	if sleeps := e.clock.Sleeps(); len(sleeps) != 1 || sleeps[0] != remote.PairingFailDelay {
		t.Fatalf("sleeps = %v, want one %s", sleeps, remote.PairingFailDelay)
	}

	// Nine more make ten in the window; the next attempt is blocked and answers at once.
	for i := 1; i < remote.PairingFailLimit; i++ {
		if rec := joinWrong(lanAddr, "dead-beef", false); rec.Code != http.StatusForbidden {
			t.Fatalf("failure %d = %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec = joinWrong(lanAddr, "dead-beef", false)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked address = %d %s", rec.Code, rec.Body)
	}
	code, _, raw := errorBody(t, rec)
	if code != "too_many_tries" {
		t.Fatalf("blocked code = %q", code)
	}
	if retry, _ := raw["retryAfter"].(float64); retry != remote.PairingFailWindow.Seconds() {
		t.Fatalf("retryAfter = %v, want %d", raw["retryAfter"], int(remote.PairingFailWindow.Seconds()))
	}
	if sleeps := e.clock.Sleeps(); len(sleeps) != remote.PairingFailLimit {
		t.Fatalf("%d waits after the block; a blocked attempt answers at once", len(sleeps))
	}

	// The block is that address's alone.
	if rec := joinWrong("10.0.0.9:5555", "dead-beef", false); rec.Code != http.StatusForbidden {
		t.Fatalf("another address = %d %s", rec.Code, rec.Body)
	}

	// A code that ran out is a wrong code.
	p := createPairing(t, e, cookie)
	e.clock.Advance(remote.PairingTTL)
	if rec := joinWrong("10.0.0.7:5555", p.Code, false); rec.Code != http.StatusForbidden {
		t.Fatalf("expired code = %d %s", rec.Code, rec.Body)
	}
}

// TestExpiredJoinAnswersGone: a request past its time answers 410 join_expired, so a machine that
// polls too late is told to ask for a new code rather than handed a token that has run out with it.
func TestExpiredJoinAnswersGone(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	p := createPairing(t, e, cookie)
	j := joinAs(t, e, p.Code, "Den PC")
	allowRequest(t, e, cookie, j.ID)

	e.clock.Advance(remote.JoinTTL)
	rec := e.do(http.MethodGet, "/api/worker/v2/join/"+j.ID, "",
		map[string]string{"X-SYP-Join": j.Secret, "X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusGone {
		t.Fatalf("poll past the request's time = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_expired" {
		t.Fatalf("poll past the request's time code = %q", code)
	}
}

// TestWorkerWireTransport: plain HTTP is for this network only; TLS is accepted from anywhere; and a
// worker's token works on the worker wire only, never on the browser's routes.
func TestWorkerWireTransport(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	// Outside the network plain HTTP is refused before any code is read.
	body := mustJSON(t, map[string]string{"code": "dead-beef", "name": "Den PC"})
	rec := doFrom(e, "203.0.113.5:4444", http.MethodPost, "/api/worker/v2/join", body, nil, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("join from outside = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "https_required" {
		t.Fatalf("join from outside code = %q", code)
	}
	rec = doFrom(e, "203.0.113.5:4444", http.MethodPost, "/api/worker/v2/hello", "", nil, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("hello from outside = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "https_required" {
		t.Fatalf("hello from outside code = %q", code)
	}
	if sleeps := e.clock.Sleeps(); len(sleeps) != 0 {
		t.Fatalf("a refused transport waited %v; nothing was read", sleeps)
	}

	// A proxy on this machine makes every client look like loopback, so a forwarding header means the
	// real client is unknown: plain HTTP is refused even from this machine, before any code is read.
	for _, header := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Forwarded-Proto"} {
		rec := doFrom(e, "127.0.0.1:5555", http.MethodPost, "/api/worker/v2/join", body,
			map[string]string{header: "8.8.8.8"}, false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("loopback join through a proxy (%s) = %d %s", header, rec.Code, rec.Body)
		}
		if code, _, _ := errorBody(t, rec); code != "https_required" {
			t.Fatalf("loopback join through a proxy (%s) code = %q", header, code)
		}
	}
	if sleeps := e.clock.Sleeps(); len(sleeps) != 0 {
		t.Fatalf("a proxied transport waited %v; nothing was read", sleeps)
	}
	// Without the header, loopback is this network: the code is what answers, after its wait.
	rec = doFrom(e, "127.0.0.1:5555", http.MethodPost, "/api/worker/v2/join", body, joinHeader(), false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("loopback join = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_refused" {
		t.Fatalf("loopback join code = %q", code)
	}

	// TLS is a proxy's termination, so it may come from anywhere: the code is then what refuses it.
	rec = doFrom(e, "203.0.113.5:4444", http.MethodPost, "/api/worker/v2/join", body, joinHeader(), true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("TLS join from outside = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_refused" {
		t.Fatalf("TLS join from outside code = %q", code)
	}

	// A paired worker's token is not a browser credential.
	a := pairWorker(t, e, cookie, "Den PC")
	rec = e.do(http.MethodGet, "/api/v2/workers", "", map[string]string{"Authorization": "Bearer " + a.Token}, false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("worker token on a page route = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "bad_token" {
		t.Fatalf("worker token on a page route code = %q", code)
	}
	// And the browser's session is not a worker token.
	rec = e.do(http.MethodPost, "/api/worker/v2/hello", "", withSession(cookie), false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a session on the worker wire = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "worker_token" {
		t.Fatalf("a session on the worker wire code = %q", code)
	}
}

// syncBuffer is a writer the client goroutine and the test both use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestClientJoinsWithThePageCommand runs the real `syp worker` against a real server: the code the page
// printed is the code the client sends, the person allows it, the client says hello, and stopping it
// leaves the worker listed. The server is the env's own handler, reached over loopback.
func TestClientJoinsWithThePageCommand(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ts := httptest.NewServer(e.srv)
	defer ts.Close()

	p := createPairing(t, e, cookie)
	words := strings.Fields(p.Command)
	address, code, _, err := remote.ParseJoinArgs(words[2:])
	if err != nil || code != p.Code || address != "192.168.1.10:8484" {
		t.Fatalf("the page's command = %q (%q, %q, %v)", p.Command, address, code, err)
	}
	// The command's address is the LAN one the page shows; the server under test is on loopback, so
	// the client uses the test's host with the page's code.
	out := &syncBuffer{}
	// The work folder is this test's own, and it starts with a lease folder an earlier run left: the client cleans
	// it at start.
	work := t.TempDir()
	stale := filepath.Join(work, remote.NewLeaseID())
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &remote.Client{
		Address: strings.TrimPrefix(ts.URL, "http://"), Code: code, Name: "Den PC", Version: "test",
		Out: out, WorkDir: work, HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	// The request waits; the person allows it.
	var requestID string
	deadline := time.Now().Add(5 * time.Second)
	for requestID == "" {
		if time.Now().After(deadline) {
			t.Fatalf("the client's join never waited: %s", out)
		}
		pending, err := e.remoteStore.Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) > 0 {
			requestID = pending[0].ID
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
	row := allowRequest(t, e, cookie, requestID)

	deadline = time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), "join: online") {
		if time.Now().After(deadline) {
			t.Fatalf("the client never came online: %s", out)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
	if list := findWorker(t, e, cookie, row.ID); list == nil || list.State != "idle" {
		t.Fatalf("the worker was never listed as paired: %+v", list)
	}
	if !strings.Contains(out.String(), "join: asking") || !strings.Contains(out.String(), "join: allowed") {
		t.Fatalf("the client's report = %s", out)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the work folder still holds a lease folder an earlier run left (%v)", err)
	}
}
