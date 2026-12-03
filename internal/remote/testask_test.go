// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// probeLog is a server that takes a test's probe posts and keeps them.
type probeLog struct {
	mu    sync.Mutex
	calls []ProbeCall
	srv   *httptest.Server
}

func newProbeLog(t *testing.T) *probeLog {
	t.Helper()
	p := &probeLog{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/worker/v2/probe" {
			http.NotFound(w, r)
			return
		}
		var in ProbeCall
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Errorf("a probe post is not the shape: %v", err)
		}
		p.mu.Lock()
		p.calls = append(p.calls, in)
		p.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *probeLog) snapshot() []ProbeCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ProbeCall(nil), p.calls...)
}

// The run a hello's answer asks for runs the pass once: each verdict goes back as its own post, then the end with the
// families it found. A later hello still asking for the same run re-sends the end rather than testing again.
func TestTheTestAskRunsThePassAndPostsItsFindingsOnce(t *testing.T) {
	log := newProbeLog(t)
	c := &Client{Address: log.srv.URL, Out: &strings.Builder{}}
	c.token = "tok"
	starts := 0
	v := hw.Verdict{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Available: true}
	c.Answer = func() (hw.Answer, bool) {
		return hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{v}}}, true
	}
	c.RunTest = func(runID string, onTest func(hw.Verdict), onDone func(hw.Answer)) bool {
		starts++
		onTest(v)
		onDone(hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{v}}})
		return true
	}
	c.runAskedTest(context.Background(), log.srv.URL, "tok", "7")
	c.runAskedTest(context.Background(), log.srv.URL, "tok", "7")
	if starts != 1 {
		t.Fatalf("the pass started %d times; want once for one run", starts)
	}
	calls := log.snapshot()
	if len(calls) != 3 {
		t.Fatalf("probe posts = %+v; want the verdict, then the end twice", calls)
	}
	if calls[0].Done || calls[0].RunID != "7" || calls[0].Encoder != "hevc_qsv" || calls[0].Family != "qsv" || !calls[0].Available {
		t.Fatalf("the verdict post = %+v", calls[0])
	}
	for _, done := range calls[1:] {
		var qsv *hw.FamilyReport
		for i := range done.Encoders {
			if done.Encoders[i].Family == "qsv" {
				qsv = &done.Encoders[i]
			}
		}
		if !done.Done || done.RunID != "7" || qsv == nil || qsv.Status != hw.FamilyOK {
			t.Fatalf("the end post = %+v; want the run's id and the tested qsv family", done)
		}
	}
}

// A machine whose build knows the ask but has no detector to run it says so at once, so the page's wait ends rather
// than hanging on a run that will never post.
func TestAClientThatCannotTestEndsTheRunAtOnce(t *testing.T) {
	log := newProbeLog(t)
	c := &Client{Address: log.srv.URL, Out: &strings.Builder{}}
	c.token = "tok"
	c.runAskedTest(context.Background(), log.srv.URL, "tok", "9")
	calls := log.snapshot()
	if len(calls) != 1 || !calls[0].Done || calls[0].RunID != "9" || calls[0].Encoders != nil {
		t.Fatalf("probe posts = %+v; want one end with no findings", calls)
	}
}

// A pass already going (the startup one, say) does not swallow the ask: a later hello asks again and starts it.
func TestATestAskWhileAPassIsGoingIsAskedAgainLater(t *testing.T) {
	log := newProbeLog(t)
	c := &Client{Address: log.srv.URL, Out: &strings.Builder{}}
	c.token = "tok"
	busy := true
	starts := 0
	c.RunTest = func(string, func(hw.Verdict), func(hw.Answer)) bool {
		starts++
		return !busy
	}
	c.runAskedTest(context.Background(), log.srv.URL, "tok", "3")
	busy = false
	c.runAskedTest(context.Background(), log.srv.URL, "tok", "3")
	if starts != 2 {
		t.Fatalf("the pass was asked for %d times; want once more after the busy answer", starts)
	}
}
