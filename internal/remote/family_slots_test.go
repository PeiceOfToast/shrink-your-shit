// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// A paired machine's card families get the places the server's hello answer names, through the same runEnv a job
// runs with. Two QSV jobs on a family of one place do not run at once.

// A hello answer that names qsv at 1 gives the run's limit 1.
func TestTheHelloAnswersPlacesReachTheRun(t *testing.T) {
	c := &Client{}
	c.setSlots(map[encode.Family]int{encode.FamilyQSV: 1})
	env := runEnv(nil, nil, nil, c.gpuSlots)
	if got := env.GPUSlots(encode.FamilyQSV); got != 1 {
		t.Errorf("QSV limit in the run = %d, want the hello answer's 1", got)
	}
}

// A hello with no familySlots (an older server), or a family it does not name, gives one place per card family, never
// no limit (-1 would let two jobs on one card both run).
func TestAnAnswerWithoutSlotsCapsEachCardFamilyAtOne(t *testing.T) {
	c := &Client{}
	env := runEnv(nil, nil, nil, c.gpuSlots)
	for _, f := range []encode.Family{encode.FamilyQSV, encode.FamilyNVENC} {
		if got := env.GPUSlots(f); got != 1 {
			t.Errorf("%s limit with no answer slots = %d, want 1", f, got)
		}
	}
	c.setSlots(map[encode.Family]int{encode.FamilyNVENC: 2})
	if got := runEnv(nil, nil, nil, c.gpuSlots).GPUSlots(encode.FamilyQSV); got != 1 {
		t.Errorf("QSV limit when the answer does not name it = %d, want 1", got)
	}
}

// Two QSV jobs on a worker with two job slots and QSV at 1: the second waits for the first's place, through the run's
// own limit and the count the flow takes (hw.TakeSlot).
func TestTwoQSVJobsOnOnePlaceDoNotRunAtOnce(t *testing.T) {
	c := &Client{}
	c.setSlots(map[encode.Family]int{encode.FamilyQSV: 1})
	env := runEnv(nil, nil, nil, c.gpuSlots)
	limit := env.GPUSlots(encode.FamilyQSV)

	first, err := hw.TakeSlot(context.Background(), string(encode.FamilyQSV), limit)
	if err != nil {
		t.Fatalf("first job's place: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	second, err := hw.TakeSlot(ctx, string(encode.FamilyQSV), limit)
	if !errors.Is(err, context.DeadlineExceeded) {
		if second != nil {
			second.Release()
		}
		t.Fatalf("second job took a QSV place while the first holds the only one (err %v)", err)
	}
	first.Release()
	again, err := hw.TakeSlot(context.Background(), string(encode.FamilyQSV), limit)
	if err != nil {
		t.Fatalf("after the first job's place is back: %v", err)
	}
	again.Release()
}

// The places a hello answer names are stored by sayHello itself and reach the run: a server answer of qsv at 2 gives
// the run's limit 2, not the one place a family the client never heard of gets. Dropping the store in sayHello turns it
// red.
func TestASayHelloAnswersPlacesReachTheRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, `{"familySlots":{"qsv":2}}`)
	}))
	defer srv.Close()
	c := &Client{Address: srv.URL}
	if _, err := c.sayHello(context.Background(), srv.URL, "token"); err != nil {
		t.Fatalf("hello = %v", err)
	}
	env := runEnv(nil, nil, nil, c.gpuSlots)
	if got := env.GPUSlots(encode.FamilyQSV); got != 2 {
		t.Errorf("QSV limit in the run after the hello = %d, want the answer's 2", got)
	}
}

// A run with no client to ask (RunJob) gets one place per card family, never -1, which would let two jobs on one card
// both run.
func TestARunWithoutAClientGetsOnePlace(t *testing.T) {
	env := runEnv(nil, nil, nil, nil)
	if got := env.GPUSlots(encode.FamilyQSV); got != 1 {
		t.Errorf("QSV limit with no client = %d, want 1", got)
	}
}
