// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/remote"
)

// The wire's version gate (remote workers PR 5, L-REM-2): a worker built against another api level is told to
// update and stops, rather than its calls being half understood. The gate runs after the transport and, on a call
// with a token, after the token, so this wire's answers to browsers and removed workers do not change. Only a call
// whose token was checked is told the version: join and join-state answer 426 without it, and the server's version
// is not handed to a caller that has not proved it is the paired worker.

// oldBuild is a worker of another api level: its X-SYP-Worker line names a number this server does not speak.
func oldBuild(level int) map[string]string {
	return map[string]string{"X-SYP-Worker": "1.2; api=" + strconv.Itoa(level)}
}

func TestAWorkerFromAnotherBuildIsToldToUpdate(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()

	// Its join, before the code is read: 426 update_worker, with no pairing attempt waited out. The join has no
	// token yet, so the refusal does not name this server's version: a stranger learns only that it must update.
	stranger := "Update this worker to the server's version."
	rec := e.do(http.MethodPost, "/api/worker/v2/join",
		mustJSON(t, map[string]string{"code": "dead-beef", "name": "Den PC"}),
		oldBuild(remote.Protocol+1), false)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("join from another build = %d %s", rec.Code, rec.Body)
	}
	code, message, _ := errorBody(t, rec)
	if code != "update_worker" || message != stranger {
		t.Fatalf("join from another build = %q %q; want the update refusal without the version", code, message)
	}
	if seen := rec.Body.String(); strings.Contains(seen, "test-version") {
		t.Fatalf("an untokened join was handed the server's version: %s", seen)
	}
	if sleeps := e.clock.Sleeps(); len(sleeps) != 0 {
		t.Fatalf("a refused build waited %v; its code was never read", sleeps)
	}
	// A line that names no number is a build this wire cannot take, the same refusal.
	if rec := e.do(http.MethodPost, "/api/worker/v2/join",
		mustJSON(t, map[string]string{"code": "dead-beef", "name": "Den PC"}),
		map[string]string{"X-SYP-Worker": "1.2"}, false); rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("join with no api level = %d %s", rec.Code, rec.Body)
	}
	// The polling half of the join is untokened too, and answers the same way.
	rec = e.do(http.MethodGet, "/api/worker/v2/join/any-id", "", oldBuild(remote.Protocol+1), false)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("join state from another build = %d %s", rec.Code, rec.Body)
	}
	if code, message, _ := errorBody(t, rec); code != "update_worker" || message != stranger {
		t.Fatalf("join state from another build = %q %q; want the refusal without the version", code, message)
	}
	if seen := rec.Body.String(); strings.Contains(seen, "test-version") {
		t.Fatalf("an untokened join state was handed the server's version: %s", seen)
	}

	// A paired worker's hello and claim: the same refusal, after its token proves it is the worker it says.
	a := pairWorker(t, e, cookie, "Den PC")
	for _, call := range []struct{ path, body string }{
		{"/api/worker/v2/hello", ""},
		{"/api/worker/v2/claim", ""},
	} {
		headers := oldBuild(remote.Protocol + 1)
		headers["Authorization"] = "Bearer " + a.Token
		rec := e.do(http.MethodPost, call.path, call.body, headers, false)
		if rec.Code != http.StatusUpgradeRequired {
			t.Fatalf("%s from another build = %d %s", call.path, rec.Code, rec.Body)
		}
		if code, message, _ := errorBody(t, rec); code != "update_worker" || message != "Update this worker to test-version." {
			t.Fatalf("%s from another build = %q %q; want the update refusal", call.path, code, message)
		}
	}

	// The build this wire speaks is taken as ever.
	rec = e.do(http.MethodPost, "/api/worker/v2/claim", "", workerAuth(a.Token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("claim from this build = %d %s", rec.Code, rec.Body)
	}
}
