// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/notify"
)

// pathMappingJSON is one mapping on the wire.
type pathMappingJSON struct {
	TheirPath string `json:"theirPath"`
	OurPath   string `json:"ourPath"`
}

// integrationResultJSON is the last test or tell of an instance.
type integrationResultJSON struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	At      string `json:"at"`
}

// integrationJSON is one connection as page 11 names it. The key is never in it.
type integrationJSON struct {
	ID           string                 `json:"id"`
	Kind         string                 `json:"kind"`
	Name         string                 `json:"name"`
	URL          string                 `json:"url"`
	HasKey       bool                   `json:"hasKey"`
	PathMappings []pathMappingJSON      `json:"pathMappings"`
	Enabled      bool                   `json:"enabled"`
	LastResult   *integrationResultJSON `json:"lastResult"`
	FailingSince *string                `json:"failingSince"`
}

// integrationTestJSON is a Test's answer: the sentence, the version, and the folders with their places on our side.
type integrationTestJSON struct {
	OK      bool                    `json:"ok"`
	Message string                  `json:"message"`
	Version *string                 `json:"version"`
	Folders []integrationFolderJSON `json:"folders"`
}

type integrationFolderJSON struct {
	TheirPath string  `json:"theirPath"`
	OurPath   *string `json:"ourPath"`
	InLibrary bool    `json:"inLibrary"`
}

func integrationOf(it notify.Integration) integrationJSON {
	out := integrationJSON{
		ID: it.ID, Kind: it.Kind, Name: it.Name, URL: it.URL, HasKey: it.HasKey, Enabled: it.Enabled,
		PathMappings: []pathMappingJSON{},
	}
	for _, m := range it.PathMappings {
		out.PathMappings = append(out.PathMappings, pathMappingJSON{TheirPath: m.TheirPath, OurPath: m.OurPath})
	}
	if it.LastOK != nil && it.LastAt != nil {
		out.LastResult = &integrationResultJSON{OK: *it.LastOK, Message: it.LastMessage, At: it.LastAt.UTC().Format(time.RFC3339)}
	}
	if it.FailingSince != nil {
		s := it.FailingSince.UTC().Format(time.RFC3339)
		out.FailingSince = &s
	}
	return out
}

func toNotifyMappings(in []pathMappingJSON) []notify.PathMapping {
	out := make([]notify.PathMapping, 0, len(in))
	for _, m := range in {
		out = append(out, notify.PathMapping{TheirPath: m.TheirPath, OurPath: m.OurPath})
	}
	return out
}

// writeIntegrationError answers a refusal with its code (400), a missing id with 404 not_found, and anything else 500.
func writeIntegrationError(w http.ResponseWriter, err error) {
	var inv notify.InvalidIntegration
	if errors.As(err, &inv) {
		writeError(w, http.StatusBadRequest, inv.Code, inv.Message, inv.Field, 0)
		return
	}
	if errors.Is(err, notify.ErrIntegrationNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "There is no such integration.", "", 0)
		return
	}
	internalError(w)
}

func integrationsStore(w http.ResponseWriter, rs *Deps) *notify.Store {
	if rs == nil || rs.Notify == nil {
		internalError(w)
		return nil
	}
	return rs.Notify
}

// getIntegrations is GET /integrations: every connection, oldest first.
func (s *Server) getIntegrations(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	st := integrationsStore(w, rs)
	if st == nil {
		return
	}
	list, err := st.ListIntegrations(r.Context())
	if err != nil {
		internalError(w)
		return
	}
	out := make([]integrationJSON, 0, len(list))
	for _, it := range list {
		out = append(out, integrationOf(it))
	}
	writeJSON(w, http.StatusOK, out)
}

// postIntegration is POST /integrations: a new connection; the key is required and never sent back.
func (s *Server) postIntegration(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	st := integrationsStore(w, rs)
	if st == nil {
		return
	}
	var body struct {
		Kind         string            `json:"kind"`
		Name         string            `json:"name"`
		URL          string            `json:"url"`
		APIKey       string            `json:"apiKey"`
		PathMappings []pathMappingJSON `json:"pathMappings"`
		Enabled      *bool             `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	it, err := st.CreateIntegration(r.Context(), notify.NewIntegration{
		Kind: body.Kind, Name: body.Name, URL: body.URL, APIKey: body.APIKey,
		PathMappings: toNotifyMappings(body.PathMappings), Enabled: body.Enabled,
	})
	if err != nil {
		writeIntegrationError(w, err)
		return
	}
	s.changed(rs, events.KindSettingsChanged, "connections")
	writeJSON(w, http.StatusCreated, integrationOf(it))
}

// patchIntegration is PATCH /integrations/{id}: any field the body has; an absent key keeps the saved one.
func (s *Server) patchIntegration(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	st := integrationsStore(w, rs)
	if st == nil {
		return
	}
	var body struct {
		Name         *string            `json:"name"`
		URL          *string            `json:"url"`
		APIKey       *string            `json:"apiKey"`
		PathMappings *[]pathMappingJSON `json:"pathMappings"`
		Enabled      *bool              `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	var patch notify.IntegrationPatch
	patch.Name, patch.URL, patch.APIKey, patch.Enabled = body.Name, body.URL, body.APIKey, body.Enabled
	if body.PathMappings != nil {
		ms := toNotifyMappings(*body.PathMappings)
		patch.PathMappings = &ms
	}
	it, err := st.UpdateIntegration(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		writeIntegrationError(w, err)
		return
	}
	s.changed(rs, events.KindSettingsChanged, "connections")
	writeJSON(w, http.StatusOK, integrationOf(it))
}

// deleteIntegration is DELETE /integrations/{id}: 204, and a second delete is 404.
func (s *Server) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	st := integrationsStore(w, rs)
	if st == nil {
		return
	}
	if err := st.DeleteIntegration(r.Context(), r.PathValue("id")); err != nil {
		writeIntegrationError(w, err)
		return
	}
	s.changed(rs, events.KindSettingsChanged, "connections")
	w.WriteHeader(http.StatusNoContent)
}

// testIntegration is POST /integrations/test: by id (the saved settings, a field given overrides for this test only)
// or a new one by kind and URL. A failed test is 200 with ok false.
func (s *Server) testIntegration(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	st := integrationsStore(w, rs)
	if st == nil {
		return
	}
	var body struct {
		ID           string             `json:"id"`
		Kind         string             `json:"kind"`
		URL          string             `json:"url"`
		APIKey       string             `json:"apiKey"`
		PathMappings *[]pathMappingJSON `json:"pathMappings"`
	}
	if !decode(w, r, &body) {
		return
	}
	req := notify.TestRequest{ID: body.ID, Kind: body.Kind, URL: body.URL, APIKey: body.APIKey}
	if body.PathMappings != nil {
		ms := toNotifyMappings(*body.PathMappings)
		req.PathMappings = &ms
	}
	libs, err := integrationLibraryPaths(r.Context(), rs)
	if err != nil {
		internalError(w)
		return
	}
	res, err := st.TestIntegration(r.Context(), req, libs)
	if err != nil {
		writeIntegrationError(w, err)
		return
	}
	out := integrationTestJSON{OK: res.OK, Message: res.Message, Version: res.Version, Folders: []integrationFolderJSON{}}
	for _, f := range res.Folders {
		out.Folders = append(out.Folders, integrationFolderJSON{TheirPath: f.TheirPath, OurPath: f.OurPath, InLibrary: f.InLibrary})
	}
	writeJSON(w, http.StatusOK, out)
}

// integrationLibraryPaths is every library's folder, for a folder's InLibrary.
func integrationLibraryPaths(ctx context.Context, rs *Deps) ([]string, error) {
	if rs.Catalog == nil {
		return nil, nil
	}
	libs, err := rs.Catalog.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(libs))
	for _, l := range libs {
		out = append(out, l.Path)
	}
	return out, nil
}
