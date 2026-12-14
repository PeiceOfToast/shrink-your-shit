// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// unknownCard is the card family the editor is given while this computer's detector has not finished its first pass.
// Nothing is known to grey the card on, so it stays offered, as the guided page has always kept it. Only the card's
// presence is read from it; no run ever picks it.
const unknownCard encode.Family = "unknown"

// cardsEnv is the env the guided page, the editor and its checks read the cards from: cardEnv, with the card kept
// offered while this computer's first pass is still running.
func (s *Server) cardsEnv(ctx context.Context, rs *Deps) flow.Env {
	env := s.cardEnv(ctx, rs)
	if env.CardFamily == "" && (rs == nil || rs.Cards == nil || !hasAnswer(rs.Cards)) {
		env.CardFamily = unknownCard
	}
	return env
}

// hasAnswer says whether the detector has finished a pass.
func hasAnswer(c CardAnswer) bool {
	_, ok := c.Current()
	return ok
}

// cardEnv is what the workers can encode with, as the workflow editor and its checks read it: the families every
// worker has that passed its test, this computer's from the detector and a paired machine's from its own report.
// A removed worker is not in the store, and a join not yet allowed is a pending request, not a worker, so neither
// counts. A paired machine that is offline still counts: a workflow outlives a worker's nap, and a run that finds no
// card falls back by ifGpuFails. A read that fails gives the empty env.
func (s *Server) cardEnv(ctx context.Context, rs *Deps) flow.Env {
	var env flow.Env
	if rs == nil {
		return env
	}
	list, err := s.workerStore(rs).List(ctx)
	if err != nil {
		return env
	}
	seen := map[string]bool{}
	for _, wk := range list {
		for _, f := range s.workerFamilies(rs, wk) {
			if f.Status != hw.FamilyOK {
				continue
			}
			if f.Family != cpuFamilyName && env.CardFamily == "" {
				env.CardFamily = encode.Family(f.Family)
			}
			for _, c := range f.Codecs {
				if c.OK && !seen[c.Name] {
					seen[c.Name] = true
					env.Encoders = append(env.Encoders, c.Name)
				}
			}
		}
	}
	return env
}
