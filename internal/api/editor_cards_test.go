// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// nvencReport is a paired machine's report on pairing: an NVENC card whose HEVC and H.264 tests passed.
func nvencReport() string {
	return fmt.Sprintf(`[{"family":%q,"label":"NVIDIA NVENC","status":"ok","codecs":[{"name":"hevc_nvenc","ok":true},{"name":"h264_nvenc","ok":true}]}]`,
		string(encode.FamilyNVENC))
}

// seedPairedNVENC adds a paired machine, not this computer, that reports an NVENC card.
func seedPairedNVENC(t *testing.T, e *env) {
	t.Helper()
	e.exec(t, `INSERT INTO workers(id, name, address, local, slots, gpu_slots, reported_encoders)
		VALUES('studio', 'Studio', '10.0.0.5', 0, 1, 0, ?)`, nvencReport())
}

// editorUseGPU runs the editor's check on a shrink-videos flow with the card on, and says whether the check greys
// useGpu and with what sentence.
func editorUseGPU(t *testing.T, e *env, cookie *http.Cookie) (bool, string) {
	t.Helper()
	f := apiFlow(t, "Card check", 5)
	var set map[string]any
	if err := json.Unmarshal(f.Steps[0].Settings, &set); err != nil {
		t.Fatal(err)
	}
	set["useGpu"] = true
	f.Steps[0].Settings = json.RawMessage(mustJSON(t, set))
	rec := e.do(http.MethodPost, "/api/v2/workflows/1/validate",
		mustJSON(t, map[string]any{"flow": f}), write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("validate = %d %s", rec.Code, rec.Body)
	}
	var rep flow.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	for _, d := range rep.Disabled {
		if d.Field == "useGpu" {
			return true, d.Why
		}
	}
	return false, ""
}

// No worker has a card at all: the card switch is greyed with the sentence the page has always shown.
func TestEditorGreysGPUWithNoCardAnywhere(t *testing.T) {
	e := newEnv(t, false)
	e.cards = &fakeCards{ok: true, ans: hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{
		{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Available: false, Reason: "no card"},
	}}}}
	e.ready()
	cookie := e.setup()
	greyed, why := editorUseGPU(t, e, cookie)
	if !greyed || why != "No worker has a graphics card." {
		t.Errorf("useGpu greyed %v, why %q; want greyed with the sentence", greyed, why)
	}
}

// This computer's detector found a card that passed: the editor offers it.
func TestEditorOffersALocalCard(t *testing.T) {
	e := newEnv(t, false)
	e.cards = qsvCards()
	e.ready()
	cookie := e.setup()
	if greyed, why := editorUseGPU(t, e, cookie); greyed {
		t.Errorf("useGpu greyed with a local card (%q); want offered", why)
	}
}

// Only a paired machine has a card, and it is not here now: the card is still offered, because a workflow outlives
// a worker's nap and a run falls back by ifGpuFails.
func TestEditorOffersAPairedWorkersCardWhenItIsOffline(t *testing.T) {
	e := newEnv(t, false)
	e.ready()
	cookie := e.setup()
	seedPairedNVENC(t, e)
	if greyed, why := editorUseGPU(t, e, cookie); greyed {
		t.Errorf("useGpu greyed with a paired NVENC card (%q); want offered", why)
	}
}

// A paired machine that was removed is no longer a worker, so its card is not offered.
func TestEditorIgnoresARemovedWorkersCard(t *testing.T) {
	e := newEnv(t, false)
	// This computer's first pass is done and found no card, so the only card anywhere is the paired one.
	e.cards = &fakeCards{ok: true, ans: hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{
		{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Available: false, Reason: "no card"},
	}}}}
	e.ready()
	cookie := e.setup()
	seedPairedNVENC(t, e)
	e.exec(t, `DELETE FROM workers WHERE id = 'studio'`)
	greyed, why := editorUseGPU(t, e, cookie)
	if !greyed || why != "No worker has a graphics card." {
		t.Errorf("useGpu greyed %v, why %q; want greyed after the worker is removed", greyed, why)
	}
}

// Publishing a flow with the card on works when a card exists: no problem, and no greyed card switch.
func TestPublishWithAGPUCardWorks(t *testing.T) {
	e := newEnv(t, false)
	e.cards = qsvCards()
	e.ready()
	cookie := e.setup()
	f := apiFlow(t, "Card publish", 5)
	var set map[string]any
	if err := json.Unmarshal(f.Steps[0].Settings, &set); err != nil {
		t.Fatal(err)
	}
	set["useGpu"] = true
	f.Steps[0].Settings = json.RawMessage(mustJSON(t, set))
	rec := e.do(http.MethodPost, "/api/v2/workflows/1/publish",
		mustJSON(t, map[string]any{"flow": f}), write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish with a card = %d %s; want 200", rec.Code, rec.Body)
	}
}

// The guided page offers the card when only a paired machine has one, the same as the editor does.
func TestGuideOffersAPairedWorkersCard(t *testing.T) {
	e := newEnv(t, false)
	e.cards = &fakeCards{ok: true, ans: hw.Answer{Inventory: hw.Inventory{Verdicts: []hw.Verdict{
		{Candidate: hw.Candidate{Encoder: "hevc_qsv", Family: encode.FamilyQSV, Codec: "hevc"}, Available: false, Reason: "no card"},
	}}}}
	e.ready()
	cookie := e.setup()
	seedPairedNVENC(t, e)
	if c := guideUseGPU(t, e, cookie); !c.Available || c.Why != "" {
		t.Errorf("use_gpu = available %v, why %q; want available with a paired NVENC card", c.Available, c.Why)
	}
}

// Before this computer's first pass the editor keeps the card offered, the same as the guide does.
func TestEditorKeepsGPUBeforeTheFirstPass(t *testing.T) {
	e := newEnv(t, false)
	e.cards = &fakeCards{ok: false}
	e.ready()
	cookie := e.setup()
	if greyed, why := editorUseGPU(t, e, cookie); greyed {
		t.Errorf("useGpu greyed before the first pass (%q); want offered, as the guide does", why)
	}
}
