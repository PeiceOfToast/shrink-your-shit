// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"net/http"
	"testing"
)

// The hello answer names each card family's places as the Workers page shows them, so a paired machine runs no more
// jobs on a family than the page says.
func TestTheHelloAnswerNamesEachCardFamilysPlaces(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	a := pairWorker(t, e, cookie, "Den PC")
	rec := e.do(http.MethodPost, "/api/worker/v2/hello", `{"encoders":[{"family":"qsv","status":"ok"}]}`, workerAuth(a.Token), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	var ans helloWireJSON
	decodeInto(t, rec, &ans)
	var page workerDetailJSON
	e.getWorkerJSON(t, cookie, "/api/v2/workers/"+ans.WorkerID, &page)
	want := familyOf(t, page.Encoders, "qsv").Slots
	if got, ok := ans.FamilySlots["qsv"]; !ok || got != want {
		t.Errorf("hello answer familySlots = %v, want qsv: %d (the page's places)", ans.FamilySlots, want)
	}
}
