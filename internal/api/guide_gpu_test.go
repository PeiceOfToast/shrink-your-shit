// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// guideUseGPU reads the use_gpu chip from the guide route.
func guideUseGPU(t *testing.T, e *env, cookie *http.Cookie) flow.GuideChip {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v2/workflows/guide", "", withSession(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("guide = %d %s", rec.Code, rec.Body)
	}
	var doc flow.GuideDoc
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, c := range doc.Chips {
		if c.ID == "use_gpu" {
			return c
		}
	}
	t.Fatal("no use_gpu chip in the guide")
	return flow.GuideChip{}
}

// With no worker that has a card able to convert, the graphics-card chip is greyed with the plain reason.
func TestGuideGreysUseGPUWithoutACard(t *testing.T) {
	e := newEnv(t, false)
	e.cards = &fakeCards{ok: true, ans: hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{
		{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Available: false, Reason: "no card"},
	}}}}
	e.ready()
	cookie := e.setup()
	c := guideUseGPU(t, e, cookie)
	if c.Available || c.Why != "No worker has a graphics card that can convert." {
		t.Errorf("use_gpu = available %v, why %q; want greyed with the plain reason", c.Available, c.Why)
	}
}

// With a card that can convert, the chip stays available.
func TestGuideKeepsUseGPUWithACard(t *testing.T) {
	e := newEnv(t, false)
	e.cards = qsvCards()
	e.ready()
	cookie := e.setup()
	if c := guideUseGPU(t, e, cookie); !c.Available || c.Why != "" {
		t.Errorf("use_gpu = available %v, why %q; want available with no reason", c.Available, c.Why)
	}
}

// Before the detector's first pass there is no answer, so the chip stays available: nothing is known to grey it on.
func TestGuideKeepsUseGPUBeforeTheFirstPass(t *testing.T) {
	e := newEnv(t, false)
	e.cards = &fakeCards{ok: false}
	e.ready()
	cookie := e.setup()
	if c := guideUseGPU(t, e, cookie); !c.Available || c.Why != "" {
		t.Errorf("before the first pass: use_gpu = available %v, why %q; want available with no reason", c.Available, c.Why)
	}
}
