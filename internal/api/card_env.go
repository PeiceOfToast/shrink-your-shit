// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"

	"github.com/PeiceOfToast/shrink-your-shit/internal/encode"
	"github.com/PeiceOfToast/shrink-your-shit/internal/flow"
	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// cardEnv is what the workers can encode with, as the workflow editor and its checks read it: the families every
// worker has that passed its test, this computer's from the detector and a paired machine's from its own report.
// A removed worker is not in the store, and a join not yet allowed is a pending request, not a worker, so neither
// counts. A paired machine that is offline still counts: a workflow outlives a worker's nap, and a run that finds no
// card falls back by ifGpuFails. A read that fails gives the empty env, which greys the card as before the first pass.
func (s *Server) cardEnv(ctx context.Context, rs *Deps) flow.Env {
	var env flow.Env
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
