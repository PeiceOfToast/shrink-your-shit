// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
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

// joinBody is what a machine sends when it asks to join, as the client does.
func joinBody(name, machine string) map[string]any {
	return map[string]any{"name": name, "os": "linux", "arch": "amd64", "version": "test",
		"encoders": []string{"cpu"}, "machineId": machine}
}

// joinAs asks to join from a machine named name, with no code, as the client does. Each call is a machine of its own,
// so two calls are two requests.
func joinAs(t *testing.T, e *env, name string) joinWireJSON {
	t.Helper()
	machine := "machine-" + strings.ReplaceAll(name, " ", "-") + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	rec := e.do(http.MethodPost, "/api/worker/v2/join", mustJSON(t, joinBody(name, machine)),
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
	j := joinAs(t, e, name)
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

// TestPairingEndToEnd is page 10's whole Add worker walk: the command, the other machine
// joining, Allow, the worker listed online while it says hello, offline a minute after it stops, and
// Remove once it is offline. The goldens are the Pairing and JoinRequest shapes and the Worker and
// status-only answers the page reads (page 10 "Data and API").
func TestPairingEndToEnd(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	// The page shows the command for the other machine: the address it asks to join, and whether it travels
	// unencrypted.
	rec := e.do(http.MethodGet, "/api/v2/workers/join-command", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join command = %d %s", rec.Code, rec.Body)
	}
	var jc joinCommandJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &jc); err != nil {
		t.Fatal(err)
	}
	if jc.Command != remote.JoinCommand("192.168.1.10:8484") {
		t.Fatalf("command = %q", jc.Command)
	}
	if !jc.PlainHTTP {
		t.Fatal("a plain HTTP request must say the join travels unencrypted")
	}
	writeGolden(t, "worker-join-command", "JoinCommand", http.MethodGet, "/api/v2/workers/join-command", rec)

	// The other machine asks to join with no code: its request waits for the person.
	rec = e.do(http.MethodPost, "/api/worker/v2/join", mustJSON(t, joinBody("Den PC", "machine-den-pc")),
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
	if len(waiting) != 1 || waiting[0].ID != j.ID || waiting[0].Name != "Den PC" || waiting[0].Address != "10.0.0.1" ||
		waiting[0].Hostname != "Den PC" || waiting[0].OS != "linux" || waiting[0].Arch != "amd64" ||
		waiting[0].Version != "test" || len(waiting[0].Encoders) != 1 || waiting[0].Encoders[0] != "cpu" || waiting[0].RequestedAt == "" {
		t.Fatalf("waiting requests = %+v", waiting)
	}
	writeGolden(t, "worker-join-requests", "JoinRequest[]", http.MethodGet, "/api/v2/workers/join-requests", rec, j.ID)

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
	j := joinAs(t, e, "Den PC")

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

// TestJoinRefusals: an address that asks to join too often is refused for a while, the other addresses are not,
// a machine the person denied is refused at once on any later request, and a request with no machine id is malformed.
func TestJoinRefusals(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	ask := func(from, name, machine string) *httptest.ResponseRecorder {
		t.Helper()
		return doFrom(e, from, http.MethodPost, "/api/worker/v2/join", mustJSON(t, joinBody(name, machine)), joinHeader(), false)
	}
	for i := range remote.JoinRateLimit {
		if rec := ask("10.0.0.7:5555", "Machine "+strconv.Itoa(i), "m-"+strconv.Itoa(i)); rec.Code != http.StatusOK {
			t.Fatalf("join %d = %d %s", i+1, rec.Code, rec.Body)
		}
	}
	rec := ask("10.0.0.7:5555", "One more", "m-more")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("join past the limit = %d %s", rec.Code, rec.Body)
	}
	code, _, raw := errorBody(t, rec)
	if code != "too_many_tries" {
		t.Fatalf("blocked code = %q", code)
	}
	if retry, _ := raw["retryAfter"].(float64); retry != remote.JoinRateWindow.Seconds() {
		t.Fatalf("retryAfter = %v, want %d", raw["retryAfter"], int(remote.JoinRateWindow.Seconds()))
	}
	if rec := ask("10.0.0.8:5555", "Elsewhere", "m-else"); rec.Code != http.StatusOK {
		t.Fatalf("another address = %d %s", rec.Code, rec.Body)
	}

	// The person denies a machine; its next request is refused at once, and makes no new request for the person.
	rec = ask("10.0.0.9:5555", "Den PC", "m-denied")
	if rec.Code != http.StatusOK {
		t.Fatalf("join = %d %s", rec.Code, rec.Body)
	}
	var j joinWireJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j.ID+"/deny", "", write(withSession(cookie)), false); rec.Code != http.StatusNoContent {
		t.Fatalf("deny = %d %s", rec.Code, rec.Body)
	}
	rec = ask("10.0.0.9:5555", "Den PC", "m-denied")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("the denied machine's next request = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_denied" {
		t.Fatalf("denied code = %q", code)
	}

	// A request with no machine id is malformed.
	rec = ask("10.0.0.9:5555", "No id", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a request with no machine id = %d %s", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "invalid_request" {
		t.Fatalf("no machine id code = %q", code)
	}
}

// TestExpiredJoinAnswersGone: a request past its time answers 410 join_expired, so a machine that
// polls too late is told to ask for a new code rather than handed a token that has run out with it.
func TestExpiredJoinAnswersGone(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	j := joinAs(t, e, "Den PC")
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

	// Outside the network plain HTTP is refused before any request is read.
	body := mustJSON(t, joinBody("Den PC", "m-wire"))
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
	// real client is unknown: plain HTTP is refused even from this machine, before any request is read.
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
	// Without the header, loopback is this network: the join is a request the person answers, with no code.
	rec = doFrom(e, "127.0.0.1:5555", http.MethodPost, "/api/worker/v2/join", body, joinHeader(), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback join = %d %s", rec.Code, rec.Body)
	}

	// TLS is a proxy's termination, so it may come from anywhere: the same request, from outside, is taken too. It is
	// another machine: the loopback join above is still waiting, and a waiting machine id is not taken from another address.
	tlsBody := mustJSON(t, joinBody("Den PC TLS", "m-wire-tls"))
	rec = doFrom(e, "203.0.113.5:4444", http.MethodPost, "/api/worker/v2/join", tlsBody, joinHeader(), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("TLS join from outside = %d %s", rec.Code, rec.Body)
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

	// The page's command names the address; the client joins the server under test, on loopback, with the same words.
	command := remote.JoinCommand("192.168.1.10:8484")
	if command != `if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s" sh --worker 192.168.1.10:8484` {
		t.Fatalf("the page's command = %q", command)
	}
	out := &syncBuffer{}
	// The work folder is this test's own, and it starts with a lease folder an earlier run left: the client cleans
	// it at start, and the credential it saves is kept.
	work := t.TempDir()
	stale := filepath.Join(work, remote.NewLeaseID())
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &remote.Client{
		Address: strings.TrimPrefix(ts.URL, "http://"), Name: "Den PC", Version: "test",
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
	saved, ok, err := remote.LoadCredential(work)
	if err != nil || !ok || saved.Token == "" || saved.WorkerID != row.ID || saved.Name != "Worker-001" {
		t.Fatalf("the saved credential = %+v, %v, %v", saved, ok, err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(work, "worker.json")); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("worker.json mode = %v (%v), want 0600", info.Mode().Perm(), err)
		}
	}
}

// A restart resumes from the saved credential with no join call, under the same worker name and token: the second
// client has no --join, and the server counts no join from it.
func TestSavedCredentialResumesWithNoJoin(t *testing.T) {
	// The claim loop takes no job on a machine without ffmpeg and ffprobe, and CI's unit tests run before those are
	// installed. Both runs get stub tools, so the claim wait does not depend on the machine's own tools.
	tools := t.TempDir()
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	media.SetToolDir(tools)
	// Cleanups run last-in first-out: the runs below stop first, then the server closes, then the tool dir is reset. A
	// defer would reset the tool dir before a run a failed check left going had stopped.
	t.Cleanup(func() { media.SetToolDir("") })
	e := newEnv(t, true)
	cookie := e.setup()
	var joins, claims atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/worker/v2/join" {
			joins.Add(1)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/worker/v2/claim" {
			claims.Add(1)
		}
		e.srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	work := t.TempDir()
	address := strings.TrimPrefix(ts.URL, "http://")

	// First run: join, get allowed, come online.
	out1 := &syncBuffer{}
	first := &remote.Client{Address: address, Name: "Den PC", Version: "test", Out: out1, WorkDir: work,
		HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond}
	stop1 := startRun(t, first)
	var requestID string
	for deadline := time.Now().Add(5 * time.Second); requestID == ""; {
		if time.Now().After(deadline) {
			t.Fatalf("the first run never waited: %s", out1)
		}
		pending, err := e.remoteStore.Pending(context.Background())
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
	waitFor(t, func() bool { return strings.Contains(out1.String(), "join: online") }, out1)
	if err := stop1(); err != nil {
		t.Fatalf("first run = %v", err)
	}
	if joins.Load() != 1 {
		t.Fatalf("the first run made %d joins, want 1", joins.Load())
	}

	// Restart with no --join: the saved token takes it straight online, with no join call.
	out2 := &syncBuffer{}
	second := &remote.Client{Name: "Den PC", Version: "test", Out: out2, WorkDir: work,
		HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond}
	stop2 := startRun(t, second)
	claimsBefore := claims.Load()
	waitFor(t, func() bool { return strings.Contains(out2.String(), "join: online") }, out2)
	// A resumed worker must reach the server for its jobs, not only for its heartbeat: its claims are sent to the server
	// it resumed, and none fails for want of an address.
	waitFor(t, func() bool { return claims.Load() > claimsBefore }, out2)
	if strings.Contains(out2.String(), "didn't answer the claim") {
		t.Fatalf("the resumed worker could not reach the server for jobs: %s", out2)
	}
	if err := stop2(); err != nil {
		t.Fatalf("second run = %v", err)
	}
	if joins.Load() != 1 {
		t.Fatalf("the restart made a join (%d in all); it must resume", joins.Load())
	}
	if !strings.Contains(out2.String(), "join: resuming as Worker-001") || strings.Contains(out2.String(), "asking") {
		t.Fatalf("the restart's report = %s", out2)
	}
	if list := findWorker(t, e, cookie, row.ID); list == nil || list.State != "idle" {
		t.Fatalf("after the restart the worker is %+v; want it heartbeating as the same worker", list)
	}

	// A --join of the same server with the credential already saved uses it: no new request.
	out3 := &syncBuffer{}
	third := &remote.Client{Address: address, Name: "Den PC", Version: "test", Out: out3, WorkDir: work,
		HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond}
	stop3 := startRun(t, third)
	waitFor(t, func() bool { return strings.Contains(out3.String(), "join: online") }, out3)
	if err := stop3(); err != nil {
		t.Fatalf("third run = %v", err)
	}
	if joins.Load() != 1 || strings.Contains(out3.String(), "asking") {
		t.Fatalf("--join of the saved server made a request (%d joins in all): %s", joins.Load(), out3)
	}
}

// startRun runs c in the background and returns stop, which cancels the run and waits for it to return with its error.
// stop is safe to call more than once. The test's cleanup also stops a run that a failed check left going.
func startRun(t *testing.T, c *remote.Client) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() {
			cancel()
			err = <-done
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

// A refused token ends a resumed run with the server's own sentence, not a retry.
func TestRefusedSavedTokenStopsTheRun(t *testing.T) {
	e := newEnv(t, true)
	e.setup()
	ts := httptest.NewServer(e.srv)
	defer ts.Close()
	work := t.TempDir()
	if err := remote.SaveCredential(work, remote.Credential{Server: "http://" + strings.TrimPrefix(ts.URL, "http://"),
		WorkerID: "gone", Name: "Worker-009", Token: "not-a-token", MachineID: "m-gone"}); err != nil {
		t.Fatal(err)
	}
	c := &remote.Client{Name: "Den PC", Version: "test", Out: &syncBuffer{}, WorkDir: work,
		HeartbeatEvery: 10 * time.Millisecond, PollEvery: 10 * time.Millisecond}
	// A regression that keeps the run going fails here in seconds, not by hanging the package.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Run(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("a refused saved token kept the run going (run error %v, ctx %v); want the server's refusal back", err, ctx.Err())
	}
}

// The pairing code routes are gone: a page or a machine that still asks for a code gets no pairing back.
func TestPairingRoutesAreGone(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v2/workers/pairings"},
		{http.MethodGet, "/api/v2/workers/pairings/abc/join-request"},
	} {
		rec := e.do(c.method, c.path, "", write(withSession(cookie)), false)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d %s; want 404 or 405", c.method, c.path, rec.Code, rec.Body)
		}
	}
}

// Two machines waiting: allowing one leaves the other listed on the page, and allowing that one works. The request
// does not depend on a code or pairing row (the field-test bug: a waiting request that was invisible).
func TestAnAllowedRequestLeavesTheOtherListed(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	first := joinAs(t, e, "Den PC")
	second := joinAs(t, e, "Other PC")
	allowRequest(t, e, cookie, first.ID)

	rec := e.do(http.MethodGet, "/api/v2/workers/join-requests", "", withSession(cookie), false)
	var waiting []joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &waiting); err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0].ID != second.ID || waiting[0].Name != "Other PC" {
		t.Fatalf("after allowing one, the list = %+v; want the other machine still waiting", waiting)
	}
	allowRequest(t, e, cookie, second.ID)
}

// waitFor polls cond until it holds, failing with the client's report if it never does.
func waitFor(t *testing.T, cond func() bool, out *syncBuffer) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("condition never held: %s", out)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A join's system fields are clipped and its encoder list is only known families, at most eight: the page shows them.
func TestAJoinKeepsItsSystemFieldsShort(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	long := strings.Repeat("x", 200)
	body := map[string]any{"name": "Den PC", "os": long, "arch": long, "version": long,
		"encoders":  []string{"nvenc", "bogus", "qsv", "vaapi", "amf", "cpu", "nvenc", "qsv", "vaapi", "amf", "cpu"},
		"machineId": "machine-short"}
	rec := e.do(http.MethodPost, "/api/worker/v2/join", mustJSON(t, body),
		map[string]string{"X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/join-requests", "", withSession(cookie), false)
	var list []joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("join requests = %s (%v); want one", rec.Body, err)
	}
	got := list[0]
	if len([]rune(got.OS)) != 64 || len([]rune(got.Arch)) != 64 || len([]rune(got.Version)) != 64 {
		t.Errorf("os, arch, version lengths = %d, %d, %d; want 64 each",
			len([]rune(got.OS)), len([]rune(got.Arch)), len([]rune(got.Version)))
	}
	if len(got.Encoders) != 8 {
		t.Errorf("encoders = %v; want the 8 known families at most", got.Encoders)
	}
	for _, f := range got.Encoders {
		if f == "bogus" {
			t.Errorf("encoders = %v; an unknown family was kept", got.Encoders)
		}
	}
}

// A machine id whose request is waiting, asked from another address, gets join_waiting and the waiting row is left alone.
func TestAWaitingMachineIDFromAnotherAddressGetsJoinWaiting(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	body := joinBody("Den PC", "machine-takeover")
	post := func(addr string) *httptest.ResponseRecorder {
		req := mustJSON(t, body)
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/worker/v2/join", strings.NewReader(req))
		r.RemoteAddr = addr
		r.Header.Set("X-SYP-Worker", "test; api="+strconv.Itoa(remote.Protocol))
		e.srv.ServeHTTP(rec, r)
		return rec
	}
	if rec := post("10.0.0.2:4000"); rec.Code != http.StatusOK {
		t.Fatalf("first join = %d %s", rec.Code, rec.Body)
	}
	rec := post("10.0.0.9:4000")
	if rec.Code != http.StatusConflict {
		t.Fatalf("the takeover = %d %s; want 409", rec.Code, rec.Body)
	}
	if code, _, _ := errorBody(t, rec); code != "join_waiting" {
		t.Fatalf("the takeover code = %q; want join_waiting", code)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/join-requests", "", withSession(cookie), false)
	var list []joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Address != "10.0.0.2" {
		t.Fatalf("the waiting row after the takeover = %s (%v); want one row at 10.0.0.2", rec.Body, err)
	}
}

// A join's os, arch and version lose control characters, as a name does: the page shows them as plain text.
func TestAJoinStripsControlCharacters(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	body := map[string]any{"name": "Den PC", "os": "lin\x00ux\x1b[2J", "arch": "am\td64", "version": "1.0\x7f",
		"encoders": []string{"cpu"}, "machineId": "machine-control"}
	rec := e.do(http.MethodPost, "/api/worker/v2/join", mustJSON(t, body),
		map[string]string{"X-SYP-Worker": "test; api=" + strconv.Itoa(remote.Protocol)}, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("join = %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/workers/join-requests", "", withSession(cookie), false)
	var list []joinRequestJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("join requests = %s (%v); want one", rec.Body, err)
	}
	if got := list[0]; got.OS != "linux[2J" || got.Arch != "amd64" || got.Version != "1.0" {
		t.Errorf("os, arch, version = %q, %q, %q; want the control characters gone", got.OS, got.Arch, got.Version)
	}
}

// TestJoinCommandNeverCarriesAHostileHost: with no join base set, the page falls back to the request's Host. A Host
// that is not a plain host:port must not reach the line the person copies and runs as root.
func TestJoinCommandNeverCarriesAHostileHost(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.srv.ready.Load().JoinBase = ""
	req := httptest.NewRequest(http.MethodGet, "/api/v2/workers/join-command", nil)
	req.RemoteAddr = lanAddr
	req.Host = "x;rm -rf $(id)"
	req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("join command = %d %s", rec.Code, rec.Body)
	}
	var jc joinCommandJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &jc); err != nil {
		t.Fatal(err)
	}
	if jc.Command != "" {
		t.Fatalf("a hostile Host got the line %q; want no line", jc.Command)
	}
}

// TestAFailedAllowLogsItsCause: when Allow fails on the server, the cause goes to the event log with the request
// id. The person sees only "Something went wrong. Try again.", so without this line the server log shows nothing.
func TestAFailedAllowLogsItsCause(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	j := joinAs(t, e, "Den PC")
	// Dropping the workers table makes the insert inside Allow fail after the request is claimed.
	if err := e.db.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TABLE workers`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ch, cancel := e.bus.Subscribe(events.Filter{Kind: events.KindError})
	defer cancel()
	rec := e.do(http.MethodPost, "/api/v2/workers/join-requests/"+j.ID+"/allow", "", write(withSession(cookie)), false)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("allow with the workers table gone = %d %s", rec.Code, rec.Body)
	}
	select {
	case ev := <-ch:
		if ev.Code != "pairing.failed" || !strings.Contains(ev.Message, j.ID) || !strings.Contains(ev.Message, "workers") {
			t.Fatalf("the logged failure = code %q message %q", ev.Code, ev.Message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the failed allow wrote nothing to the event log")
	}
}
