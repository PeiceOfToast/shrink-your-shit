// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSonarr answers the status and root folder calls for the key "good".
func fakeSonarr(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/system/status":
			_, _ = w.Write([]byte(`{"version":"4.0.1"}`))
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"path":"/tv"}]`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The connections' routes: create, list (no key), rename without a key, test by id, delete, a second delete, and the
// refusals with their codes.
func TestIntegrationsRoutes(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	sonarr := fakeSonarr(t)
	c := withSession(cookie)

	rec := e.do(http.MethodPost, "/api/v2/integrations", `{"kind":"sonarr","url":"`+sonarr.URL+`","apiKey":"good","pathMappings":[{"theirPath":"/tv","ourPath":"/mnt/tv"}]}`, write(c), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "good") {
		t.Errorf("the key is in the create answer: %s", rec.Body)
	}
	var made struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		HasKey bool   `json:"hasKey"`
	}
	decodeInto(t, rec, &made)
	if made.Name != "Sonarr" || !made.HasKey || made.ID == "" {
		t.Fatalf("created = %+v", made)
	}

	list := e.do(http.MethodGet, "/api/v2/integrations", "", c, false)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "good") || !strings.Contains(list.Body.String(), `"hasKey":true`) {
		t.Errorf("list = %d %s; want the instance with hasKey and no key", list.Code, list.Body)
	}

	renamed := e.do(http.MethodPatch, "/api/v2/integrations/"+made.ID, `{"name":"Den"}`, write(c), false)
	if renamed.Code != http.StatusOK || !strings.Contains(renamed.Body.String(), `"name":"Den"`) || !strings.Contains(renamed.Body.String(), `"hasKey":true`) {
		t.Errorf("rename without a key = %d %s", renamed.Code, renamed.Body)
	}

	test := e.do(http.MethodPost, "/api/v2/integrations/test", `{"id":"`+made.ID+`"}`, write(c), false)
	var res struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		Version string `json:"version"`
		Folders []struct {
			TheirPath string  `json:"theirPath"`
			OurPath   *string `json:"ourPath"`
			InLibrary bool    `json:"inLibrary"`
		} `json:"folders"`
	}
	decodeInto(t, test, &res)
	if test.Code != http.StatusOK || !res.OK || res.Message != "Connected to Sonarr 4.0.1." || res.Version != "4.0.1" {
		t.Fatalf("test by id = %d %s", test.Code, test.Body)
	}
	if len(res.Folders) != 1 || res.Folders[0].OurPath == nil || *res.Folders[0].OurPath != "/mnt/tv" {
		t.Errorf("folders = %+v, want /tv mapped to /mnt/tv", res.Folders)
	}

	if rec := e.do(http.MethodDelete, "/api/v2/integrations/"+made.ID, "", write(c), false); rec.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s, want 204", rec.Code, rec.Body)
	}
	again := e.do(http.MethodDelete, "/api/v2/integrations/"+made.ID, "", write(c), false)
	if again.Code != http.StatusNotFound || !strings.Contains(again.Body.String(), "not_found") || !strings.Contains(again.Body.String(), "There is no such integration.") {
		t.Errorf("second delete = %d %s, want 404 not_found", again.Code, again.Body)
	}

	for body, code := range map[string]string{
		`{"kind":"ftp","url":"http://x","apiKey":"k"}`:                                                       "invalid_kind",
		`{"kind":"sonarr","url":"ftp://x","apiKey":"k"}`:                                                     "invalid_url",
		`{"kind":"sonarr","url":"http://x"}`:                                                                 "missing_key",
		`{"kind":"sonarr","url":"http://x","apiKey":"k","pathMappings":[{"theirPath":"tv","ourPath":"/m"}]}`: "invalid_mapping",
	} {
		rec := e.do(http.MethodPost, "/api/v2/integrations", body, write(c), false)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), code) {
			t.Errorf("create %s = %d %s, want 400 %s", body, rec.Code, rec.Body, code)
		}
	}
	var raw []json.RawMessage
	decodeInto(t, e.do(http.MethodGet, "/api/v2/integrations", "", c, false), &raw)
	if len(raw) != 0 {
		t.Errorf("refused creates left %d instances", len(raw))
	}
}
