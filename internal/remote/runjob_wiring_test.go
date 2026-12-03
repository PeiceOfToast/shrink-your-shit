// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/media"
)

// answerWithCards names an nvenc card before a qsv one, so a picker left on the engine's own order chooses nvenc.
func answerWithCards() func() (hw.Answer, bool) {
	return func() (hw.Answer, bool) {
		return hw.Answer{Devices: []hw.DeviceRecord{
			{Candidate: hw.Candidate{Encoder: "hevc_nvenc", Family: encode.FamilyNVENC, Codec: "hevc"}, Decode: true, Scale: true},
			{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Decode: true, Scale: true},
		}}, true
	}
}

// TestARunGetsTheLeasesPickerAndTheClientsWatch pins the merge's wiring on both of this machine's run paths: the env a
// job's flow is given carries the picker for the family the lease named (nil on the processor: cpu, or a server that
// names no family) and the client's own progress watch, so the renew carries the encode's position.
//
// Mutants: nil in place of c.pick(job.Family) on either path leaves env.Pick nil where the lease named qsv (transfer:
// runjob.go's runEnv call in runTransfer; mounted: runJob's runMountedWith call); nil in place of &c.watch on either
// path leaves env.Progress nil.
func TestARunGetsTheLeasesPickerAndTheClientsWatch(t *testing.T) {
	const transfer, mounted = "transfer", "mounted"
	for _, tc := range []struct {
		path, family string
		wantPicker   bool
	}{
		{mounted, string(encode.FamilyQSV), true},
		{mounted, string(encode.FamilyCPU), false},
		{mounted, "", false},
		{transfer, string(encode.FamilyQSV), true},
		{transfer, string(encode.FamilyCPU), false},
		{transfer, "", false},
	} {
		t.Run(tc.path+"-"+tc.family, func(t *testing.T) {
			shortTransfer(t)
			c := &Client{Answer: answerWithCards()}
			job := ClaimedJob{ID: "42", Path: "/library/one.mkv", Family: tc.family}
			if tc.path == transfer {
				srv := &transferServer{original: []byte("original bytes"), parts: map[string][]byte{}}
				ts := httptest.NewServer(srv)
				defer ts.Close()
				c.Address, c.WorkDir = ts.URL, t.TempDir()
				c.token = "test-token"
				job = aNoMountJob()
				job.Family = tc.family
			}
			var env flow.Env
			c.FlowRun = func(_ context.Context, _ flow.RunInput, e flow.Env) flow.Result {
				env = e
				return flow.Result{Outcome: flow.OutcomeFatal}
			}

			c.runJob(context.Background(), job, func(Event) {})

			if tc.wantPicker {
				if env.Pick == nil {
					t.Fatal("the run got no picker; want the qsv family's, which the lease named")
				}
				got, err := env.Pick(flow.Want{Codec: encode.CodecHEVC})
				if err != nil || len(got.Rungs) == 0 || string(got.Rungs[0].Family) != string(encode.FamilyQSV) {
					t.Errorf("the run's picker chose %+v, %v; want a qsv rung even though nvenc comes first in the pass", got, err)
				}
			} else if env.Pick != nil {
				t.Errorf("the lease named %q, so the run runs on the processor; it got a card picker", tc.family)
			}

			if env.Progress == nil {
				t.Fatal("the run got no progress watch; want the client's own, so the renew carries the encode's position")
			}
			env.Progress(media.Progress{OutTime: 3 * time.Second, TotalSize: 7})
			if p := c.watch.get(); p == nil || p.OutTimeUs != 3_000_000 || p.Size != 7 {
				t.Errorf("the watch reads %+v after the run reported its position; want 3s and 7 bytes, in the client's own watch", p)
			}
		})
	}
}
