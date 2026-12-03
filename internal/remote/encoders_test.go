// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// A paired machine's heartbeat carries the encoder families its own tests found, so the server can list them (the
// encoders API doc).
func TestTheHeartbeatCarriesTheEncoderReport(t *testing.T) {
	got := make(chan HelloCall, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/worker/v2/hello" {
			http.NotFound(w, r)
			return
		}
		var in HelloCall
		_ = json.NewDecoder(r.Body).Decode(&in)
		select {
		case got <- in:
		default:
		}
		_, _ = w.Write([]byte(`{"workerId":"w1","name":"Den PC"}`))
	}))
	defer srv.Close()
	c := &Client{Address: srv.URL, HeartbeatEvery: time.Hour, Out: &strings.Builder{},
		Answer: func() (hw.Answer, bool) {
			return hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{{
				Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"},
				Available: true,
			}}}}, true
		}}
	c.token = "test-token"
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.heartbeat(ctx, srv.URL, "test-token"); err != nil {
		t.Fatalf("heartbeat = %v", err)
	}
	select {
	case in := <-got:
		if len(in.Encoders) == 0 || in.Encoders[0].Family != "qsv" || in.Encoders[0].Status != hw.FamilyOK {
			t.Fatalf("the heartbeat's encoders = %+v, want the qsv family as it tested", in.Encoders)
		}
		// The same hello says this build understands the test ask, so the page may start one on this machine.
		if !in.CanTest {
			t.Fatal("the heartbeat did not say this build can run a test the page asks for")
		}
	default:
		t.Fatal("the heartbeat carried no encoder list")
	}
}

// The lease names the family, and the picker offers only that family's card even when another card comes first in
// the pass (the encoders API doc). The processor, and a lease that names no family, leaves the job to the processor.
func TestTheLeaseFamilyRestrictsThePicker(t *testing.T) {
	c := &Client{Answer: func() (hw.Answer, bool) {
		return hw.Answer{Devices: []hw.DeviceRecord{
			{Candidate: hw.Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc"}, Decode: true, Scale: true},
			{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Decode: true, Scale: true},
		}}, true
	}}
	want := flow.Want{Codec: encode.CodecHEVC}
	for _, family := range []string{"nvenc", "qsv"} {
		pick := c.pick(family)
		if pick == nil {
			t.Fatalf("pick(%q) is nil; want that family's picker", family)
		}
		got, err := pick(want)
		if err != nil || len(got.Rungs) == 0 || string(got.Rungs[0].Family) != family {
			t.Errorf("pick(%q) = %+v, %v; want a %s rung", family, got, err, family)
		}
	}
	for _, family := range []string{"", "cpu"} {
		if pick := c.pick(family); pick != nil {
			t.Errorf("pick(%q) is a card picker; want the processor", family)
		}
	}
}
