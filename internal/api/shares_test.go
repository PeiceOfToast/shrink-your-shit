// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/share"
)

// fakeMounter stands in for the root helper: it records what it was asked, makes a real folder for
// each share (so a library can be added on the point, as with the helper) and answers a real folder
// for a test mount so the service's stat succeeds.
type fakeMounter struct {
	mu       sync.Mutex
	base     string
	testAt   string
	fail     map[string]*share.MountError
	mounts   []share.Spec
	unmounts []share.Spec
}

func newFakeMounter(base string) *fakeMounter {
	return &fakeMounter{base: base, testAt: base, fail: map[string]*share.MountError{}}
}

// failOn makes the fake refuse one source, as a helper that cannot reach the server would.
func (m *fakeMounter) failOn(source string, err *share.MountError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail[source] = err
}

// heal makes a source answer again.
func (m *fakeMounter) heal() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = map[string]*share.MountError{}
}

func (m *fakeMounter) Mount(_ context.Context, spec share.Spec) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mounts = append(m.mounts, spec)
	if err := m.fail[spec.Address.Source]; err != nil {
		return "", err
	}
	if spec.ID == 0 {
		return m.testAt, nil
	}
	point := filepath.Join(m.base, strconv.FormatInt(spec.ID, 10))
	if err := os.MkdirAll(point, 0o755); err != nil {
		return "", err
	}
	return point, nil
}

func (m *fakeMounter) Unmount(_ context.Context, spec share.Spec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unmounts = append(m.unmounts, spec)
	return nil
}

func (m *fakeMounter) mountCalls() []share.Spec {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]share.Spec(nil), m.mounts...)
}

func (m *fakeMounter) unmountCalls() []share.Spec {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]share.Spec(nil), m.unmounts...)
}

func shareHeaders(cookie *http.Cookie) map[string]string {
	return map[string]string{"Cookie": cookie.String()}
}

// TestSharesStartEmptyAndSayHelperMode pins the list's shape before anything is added: items is a
// list, never null, and the mode says this computer can mount its own shares.
func TestSharesStartEmptyAndSayHelperMode(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	rec := e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var body struct {
		Mode  string            `json:"mode"`
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Mode != "helper" {
		t.Errorf("mode = %q, want helper", body.Mode)
	}
	if body.Items == nil || len(body.Items) != 0 {
		t.Errorf("items = %v, want an empty list", body.Items)
	}
}

// TestAddShareSealsThePasswordAndNeverLeaksIt: the row stores no readable password, the answer has
// hasPassword only, and the events log holds no copy either.
func TestAddShareSealsThePasswordAndNeverLeaksIt(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	const password = "hunter2-hunter2"
	body := mustJSON(t, map[string]any{
		"address": `\\nas\media\Films`, "username": `WORKGROUP\viewer`, "password": password,
	})
	rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), password) {
		t.Fatalf("the answer carries the password: %s", rec.Body)
	}
	var row struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Type        string `json:"type"`
		Address     string `json:"address"`
		Username    string `json:"username"`
		HasPassword bool   `json:"hasPassword"`
		Connected   bool   `json:"connected"`
		Point       string `json:"point"`
		Since       string `json:"since"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.ID != "1" || row.Name != "Films" || row.Type != "smb" ||
		row.Address != "//nas/media/Films" || row.Username != `WORKGROUP\viewer` {
		t.Errorf("share row = %+v", row)
	}
	if !row.HasPassword {
		t.Error("hasPassword = false, want true")
	}
	if !row.Connected || row.Point != filepath.Join(e.mounter.base, "1") || row.Since == "" {
		t.Errorf("connection = %+v, want it mounted with since", row)
	}
	specs := e.mounter.mountCalls()
	if len(specs) != 1 {
		t.Fatalf("mount calls = %d, want 1", len(specs))
	}
	if specs[0].Username != "viewer" || specs[0].Domain != "WORKGROUP" {
		t.Errorf("helper got username %q domain %q, want the two parts", specs[0].Username, specs[0].Domain)
	}
	if string(specs[0].Password) != password {
		t.Error("the helper did not get the password")
	}

	var sealed []byte
	if err := e.db.Read().QueryRow(`SELECT password_sealed FROM shares WHERE id = 1`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(password)) {
		t.Fatal("the stored password is readable in clear")
	}
	plain, err := e.access.Unseal(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != password {
		t.Errorf("the sealed password opened to %q", plain)
	}

	// The list answer is the other place the row is rendered: it must not carry it either.
	rec = e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false)
	if strings.Contains(rec.Body.String(), password) {
		t.Fatalf("the list carries the password: %s", rec.Body)
	}
	e.closeBus()
	evs, _, err := e.bus.Query(t.Context(), events.Filter{}, events.Page{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(password)) {
			t.Fatalf("event %d carries the password: %s", ev.Seq, raw)
		}
	}
}

// TestAddShareWithAFailedMountIsKeptNotConnected is question 1: the share is saved and Try again
// has something to retry, rather than losing what the person typed.
func TestAddShareWithAFailedMountIsKeptNotConnected(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.mounter.failOn("//offline/media", &share.MountError{
		Reason: share.ReasonUnreachable, Message: "The share did not answer.",
	})
	body := mustJSON(t, map[string]any{
		"address": "//offline/media", "username": "viewer", "password": "hunter2-hunter2",
	})
	rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var row struct {
		ID        string `json:"id"`
		Connected bool   `json:"connected"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.Connected {
		t.Error("a share whose first mount failed is connected")
	}
	if row.Reason != "The share did not answer." {
		t.Errorf("reason = %q", row.Reason)
	}
	rec = e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false)
	if !strings.Contains(rec.Body.String(), `"id":"1"`) {
		t.Fatalf("the failed share was not kept: %s", rec.Body)
	}
}

// TestTestShareAnswersOkOrAReason: Test never saves and never mounts as a library; it answers the
// page's one question with a code and a sentence.
func TestTestShareAnswersOkOrAReason(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.mounter.failOn("//offline/media", &share.MountError{
		Reason: share.ReasonUnreachable, Message: "The share did not answer.",
	})
	ok := mustJSON(t, map[string]any{"address": "//nas/media", "username": "viewer", "password": "pw-1234-5678"})
	rec := e.do(http.MethodPost, "/api/v2/shares/test", ok, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("ok test: status %d, body %q", rec.Code, rec.Body)
	}
	bad := mustJSON(t, map[string]any{"address": "//offline/media", "username": "viewer", "password": "pw-1234-5678"})
	rec = e.do(http.MethodPost, "/api/v2/shares/test", bad, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("failed test: status %d, body %s", rec.Code, rec.Body)
	}
	var answer struct {
		OK      bool   `json:"ok"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.OK || answer.Reason != "unreachable" || answer.Message != "The share did not answer." {
		t.Errorf("failed test answer = %+v", answer)
	}
	// A test mounts for itself and unmounts again; nothing is saved.
	calls := e.mounter.mountCalls()
	if len(calls) != 2 || calls[0].ID != 0 || calls[1].ID != 0 {
		t.Errorf("mount calls = %+v, want two test mounts (ID 0)", calls)
	}
	if n := len(e.mounter.unmountCalls()); n != 1 {
		t.Errorf("unmount calls = %d, want the one successful test mount unmounted", n)
	}
	if rec := e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("a test saved a share: %s", rec.Body)
	}
}

// TestShareFormErrorsPointAtTheField: the address decides the type; a password is required for an
// SMB sign-in; NFS takes none. Each refusal is 400 with the field the form highlights.
func TestShareFormErrorsPointAtTheField(t *testing.T) {
	cases := []struct {
		name  string
		body  map[string]any
		code  string
		field string
	}{
		{"empty address", map[string]any{"username": "u", "password": "pw-1234-5678"}, "invalid_address", "address"},
		{"unknown shape", map[string]any{"address": "nas/media", "username": "u", "password": "pw-1234-5678"}, "invalid_address", "address"},
		{"type disagrees", map[string]any{"type": "nfs", "address": "//nas/media", "username": "u", "password": "pw-1234-5678"}, "invalid_address", "address"},
		{"unknown type", map[string]any{"type": "ftp", "address": "//nas/media", "username": "u", "password": "pw-1234-5678"}, "invalid_type", "type"},
		{"no password", map[string]any{"address": "//nas/media", "username": "u"}, "missing_password", "password"},
		{"guest with password", map[string]any{"address": "//nas/media", "guest": true, "password": "pw-1234-5678"}, "invalid_request", "password"},
		{"nfs with password", map[string]any{"address": "nas:/export", "password": "pw-1234-5678"}, "invalid_request", "password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, true)
			cookie := e.setup()
			rec := e.do(http.MethodPost, "/api/v2/shares", mustJSON(t, tc.body), write(shareHeaders(cookie)), false)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, body %s", rec.Code, rec.Body)
			}
			var body struct {
				Error struct {
					Code  string `json:"code"`
					Field string `json:"field"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Error.Code != tc.code || body.Error.Field != tc.field {
				t.Errorf("error = %+v, want %s on %s", body.Error, tc.code, tc.field)
			}
			if n := len(e.mounter.mountCalls()); n != 0 {
				t.Errorf("a refused form reached the helper %d times", n)
			}
		})
	}
}

// TestNFSShareNeedsNoPassword: an export mounts with no sign-in, and the row says so.
func TestNFSShareNeedsNoPassword(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	body := mustJSON(t, map[string]any{"address": "nas:/export/Films"})
	rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var row struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		Address     string `json:"address"`
		HasPassword bool   `json:"hasPassword"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.Name != "Films" || row.Type != "nfs" || row.Address != "nas:/export/Films" || row.HasPassword {
		t.Errorf("row = %+v", row)
	}
	if p := e.mounter.mountCalls()[0].Password; p != nil {
		t.Errorf("the helper got a password for an NFS export: %q", p)
	}
	// The helper mounts the whole export path, not its first folder and a subfolder.
	if a := e.mounter.mountCalls()[0].Address; a.Source != "nas:/export/Films" || a.Sub != "" {
		t.Errorf("the helper got source %q sub %q, want the whole path", a.Source, a.Sub)
	}
}

// TestReconnectAnswersTheShareAndRecordsTheOutcome: the retry that follows a not-connected save.
func TestReconnectAnswersTheShareAndRecordsTheOutcome(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	e.mounter.failOn("//nas/media", &share.MountError{Reason: share.ReasonUnreachable, Message: "The share did not answer."})
	body := mustJSON(t, map[string]any{"address": "//nas/media", "username": "viewer", "password": "pw-1234-5678"})
	if rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	e.mounter.heal()
	rec := e.do(http.MethodPost, "/api/v2/shares/1/reconnect", "", write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconnect: %d %s", rec.Code, rec.Body)
	}
	var row struct {
		ID        string `json:"id"`
		Connected bool   `json:"connected"`
		Point     string `json:"point"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.ID != "1" || !row.Connected || row.Point != filepath.Join(e.mounter.base, "1") || row.Reason != "" {
		t.Errorf("reconnected share = %+v", row)
	}
	if rec := e.do(http.MethodPost, "/api/v2/shares/99/reconnect", "", write(shareHeaders(cookie)), false); rec.Code != http.StatusNotFound {
		t.Errorf("unknown share: status %d, body %s", rec.Code, rec.Body)
	}
}

// TestDeleteShareRefusesWhileALibraryUsesIt then forgets the share and unmounts it.
func TestDeleteShareRefusesWhileALibraryUsesIt(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	body := mustJSON(t, map[string]any{"address": "//nas/media", "username": "viewer", "password": "pw-1234-5678"})
	if rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if err := e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO libraries (name, path, share_id, watch) VALUES ('Films', '/srv/films', 1, 'daily')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rec := e.do(http.MethodDelete, "/api/v2/shares/1", "", write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("in-use delete: status %d, body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "share_in_use") {
		t.Errorf("in-use delete body = %s", rec.Body)
	}
	if err := e.db.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE libraries SET share_id = NULL WHERE path = '/srv/films'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodDelete, "/api/v2/shares/1", "", write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: status %d, body %s", rec.Code, rec.Body)
	}
	if n := len(e.mounter.unmountCalls()); n != 1 {
		t.Errorf("unmount calls = %d, want 1", n)
	}
	if rec := e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("the deleted share is still listed: %s", rec.Body)
	}
	if rec := e.do(http.MethodDelete, "/api/v2/shares/1", "", write(shareHeaders(cookie)), false); rec.Code != http.StatusNotFound {
		t.Errorf("deleting twice: status %d, body %s", rec.Code, rec.Body)
	}
}

// mustAddShare adds one share through the API and answers its row's point.
func mustAddShare(t *testing.T, e *env, cookie *http.Cookie, address, username, password string) string {
	t.Helper()
	body := mustJSON(t, map[string]any{"address": address, "username": username, "password": password})
	rec := e.do(http.MethodPost, "/api/v2/shares", body, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add share %s: %d %s", address, rec.Code, rec.Body)
	}
	var row struct {
		Point string `json:"point"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	return row.Point
}

// TestAddLibraryOnAShareStartsTheFirstScan: a library added on a share gets the same first scan as a
// local one, even with no workflow yet: it counts the files the share holds.
func TestAddLibraryOnAShareStartsTheFirstScan(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")

	rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add library: %d %s", rec.Code, rec.Body)
	}
	var row struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	id, _ := strconv.ParseInt(row.ID, 10, 64)
	got := e.nextScan()
	if got.ID != id || got.Path != point || got.ShareID == nil || *got.ShareID != 1 {
		t.Fatalf("first scan = %+v, want library %d on share 1 at %s", got, id, point)
	}
}

// TestAddLibraryOnAShareTakesTheSharesFolder: Add with a shareId mounts the share (the helper leaves
// a mounted one alone), and the library is added on the point the helper chose, with the share's own
// name when the form left it empty and the shareId on the row.
func TestAddLibraryOnAShareTakesTheSharesFolder(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")

	rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add library: %d %s", rec.Code, rec.Body)
	}
	var row struct {
		Name    string  `json:"name"`
		Path    string  `json:"path"`
		ShareID *string `json:"shareId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.Path != point {
		t.Errorf("path = %q, want the share's point %q", row.Path, point)
	}
	if row.Name != "media" {
		t.Errorf("name = %q, want the share's own name", row.Name)
	}
	if row.ShareID == nil || *row.ShareID != "1" {
		t.Errorf("shareId = %v, want 1", row.ShareID)
	}
	// The add mounts it again: the helper answers a share it already mounted with the same point.
	specs := e.mounter.mountCalls()
	if len(specs) < 2 || specs[len(specs)-1].ID != 1 || specs[len(specs)-1].Address.Sub != "" {
		t.Errorf("last mount = %+v, want the share's whole source", specs)
	}
}

// TestAddLibraryOnAShareUsesTheAddressesSubfolder: a share saved on //nas/media/Films is mounted
// whole and its folder is inside the mount, so the library's path is the point plus Films. A share
// without that folder is refused with a sentence that names it.
func TestAddLibraryOnAShareUsesTheAddressesSubfolder(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media\Films`, "viewer", "pw-1234-5678")

	rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing subfolder: %d %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "no folder named Films") || !strings.Contains(body, `"field":"shareId"`) {
		t.Fatalf("missing subfolder answer = %s", body)
	}
	if err := os.MkdirAll(filepath.Join(point, "Films"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add library: %d %s", rec.Code, rec.Body)
	}
	var row struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(point, "Films"); row.Path != want {
		t.Errorf("path = %q, want %q", row.Path, want)
	}
}

// TestAddLibraryOnAShareRefusesALinkedSubfolder: the share's server decides what its folders are. A
// subfolder that is a link out of the mount (an NFS absolute link resolves on this computer) must not
// become a library, or replace would move and write files in a local folder.
func TestAddLibraryOnAShareRefusesALinkedSubfolder(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media\Films`, "viewer", "pw-1234-5678")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(point, "Films")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no folder named Films") {
		t.Fatalf("linked subfolder: %d %s, want 400", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodGet, "/api/v2/libraries", "", withSession(cookie), false)
	if strings.Contains(rec.Body.String(), "Films") {
		t.Errorf("a library was added on the link: %s", rec.Body)
	}
}

// TestAddLibraryOnADownShareIsRefused: a share the helper could not mount has no folder to add, and
// the answer says what the helper said. Nothing is added.
func TestAddLibraryOnADownShareIsRefused(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")
	const sentence = "The server did not answer. Check its address and try again."
	e.mounter.failOn("//nas/media", &share.MountError{Reason: share.ReasonUnreachable, Message: sentence})

	rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("down share: %d %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "share_down") || !strings.Contains(body, sentence) {
		t.Fatalf("down share answer = %s", body)
	}
	if rec := e.do(http.MethodGet, "/api/v2/libraries", "", write(withSession(cookie)), false); !strings.Contains(rec.Body.String(), `[]`) {
		t.Errorf("the refused add still added a library: %s", rec.Body)
	}
	rec = e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"9"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown share: %d %s", rec.Code, rec.Body)
	}
}

// TestHostModeSaysSoAndRefusesAShareAdd: without the root helper GET /shares names host mode with
// its sentence, and Add cannot mount the share for the person, so it refuses instead of guessing at
// a folder that may not be the share at all.
func TestHostModeSaysSoAndRefusesAShareAdd(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")
	e.shares.HostMode(share.NoHelperReason)

	rec := e.do(http.MethodGet, "/api/v2/shares", "", shareHeaders(cookie), false)
	var body struct {
		Mode       string `json:"mode"`
		ModeReason string `json:"modeReason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Mode != "host" || body.ModeReason != share.NoHelperReason {
		t.Errorf("mode = %q reason = %q, want host mode with its sentence", body.Mode, body.ModeReason)
	}

	before := len(e.mounter.mountCalls())
	rec = e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("host add: %d %s", rec.Code, rec.Body)
	}
	if b := rec.Body.String(); !strings.Contains(b, "no share helper") || !strings.Contains(b, `"field":"shareId"`) {
		t.Fatalf("host add answer = %s", b)
	}
	if got := len(e.mounter.mountCalls()); got != before {
		t.Errorf("host mode tried to mount: %d calls, want %d", got, before)
	}
}

// TestSavingTheSameShareTwiceKeepsOneRow: the address written another way and the same sign-in is
// the same share, so the second save answers 200 with the first row's id and its password replaced,
// instead of adding a row (#922). A different sign-in is a different share.
func TestSavingTheSameShareTwiceKeepsOneRow(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	first := mustJSON(t, map[string]any{"address": `\\nas\media\Films`, "username": `WORKGROUP\viewer`, "password": "first-password"})
	if rec := e.do(http.MethodPost, "/api/v2/shares", first, write(shareHeaders(cookie)), false); rec.Code != http.StatusCreated {
		t.Fatalf("first save: %d %s", rec.Code, rec.Body)
	}
	second := mustJSON(t, map[string]any{"address": "//nas/media/Films", "username": `WORKGROUP\viewer`, "password": "second-password"})
	rec := e.do(http.MethodPost, "/api/v2/shares", second, write(shareHeaders(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("second save: %d %s, want 200", rec.Code, rec.Body)
	}
	var row struct {
		ID          string `json:"id"`
		HasPassword bool   `json:"hasPassword"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row.ID != "1" || !row.HasPassword {
		t.Errorf("second save answered %+v, want the first share with a password", row)
	}
	var rows int
	if err := e.db.Read().QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("shares rows = %d, want 1", rows)
	}
	// The helper is asked to mount the share again with the password just saved, and that is the
	// password the row keeps sealed.
	specs := e.mounter.mountCalls()
	if last := specs[len(specs)-1]; string(last.Password) != "second-password" {
		t.Errorf("the helper got password %q, want the one just saved", last.Password)
	}
	var sealed []byte
	if err := e.db.Read().QueryRow(`SELECT password_sealed FROM shares WHERE id = 1`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := e.access.Unseal(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "second-password" {
		t.Errorf("the saved password opened to %q", plain)
	}

	other := mustJSON(t, map[string]any{"address": "//nas/media/Films", "username": "someone", "password": "other-password"})
	if rec := e.do(http.MethodPost, "/api/v2/shares", other, write(shareHeaders(cookie)), false); rec.Code != http.StatusCreated {
		t.Fatalf("other sign-in: %d %s, want a new share", rec.Code, rec.Body)
	}
	if err := e.db.Read().QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Errorf("shares rows = %d after a second sign-in, want 2", rows)
	}

	// The Guest tick follows the form on a re-save (#952 review2): with no username a guest save and a
	// credentialed one share a key, so each direction must reach the same row and change its sign-in.
	type signInRow struct {
		ID          string `json:"id"`
		Guest       bool   `json:"guest"`
		HasPassword bool   `json:"hasPassword"`
	}
	save := func(body map[string]any) (int, signInRow, share.Spec) {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v2/shares", mustJSON(t, body), write(shareHeaders(cookie)), false)
		var row signInRow
		if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
		}
		specs := e.mounter.mountCalls()
		return rec.Code, row, specs[len(specs)-1]
	}
	code, signed, spec := save(map[string]any{"address": "//nas/media/Films", "guest": true})
	if code != http.StatusCreated || !signed.Guest || signed.HasPassword {
		t.Fatalf("guest save: %d %+v, want a new guest row with no password", code, signed)
	}
	if !spec.Guest || len(spec.Password) != 0 {
		t.Errorf("the helper got guest=%v with a password, want a guest mount", spec.Guest)
	}
	guestID := signed.ID

	// Guest to a login: the same row takes the credentials, and the retried mount carries them.
	code, signed, spec = save(map[string]any{"address": "//nas/media/Films", "password": "pw-1234-5678"})
	if code != http.StatusOK || signed.ID != guestID || signed.Guest || !signed.HasPassword {
		t.Fatalf("guest to login: %d %+v, want the guest row now with a password", code, signed)
	}
	if spec.Guest || string(spec.Password) != "pw-1234-5678" {
		t.Errorf("the helper got guest=%v password=%q, want the credentials just saved", spec.Guest, spec.Password)
	}

	// A login back to guest: the tick clears the password, and the mount asks for a guest sign-in.
	code, signed, spec = save(map[string]any{"address": "//nas/media/Films", "guest": true})
	if code != http.StatusOK || signed.ID != guestID || !signed.Guest || signed.HasPassword {
		t.Fatalf("login to guest: %d %+v, want the row back to guest with no password", code, signed)
	}
	if !spec.Guest || len(spec.Password) != 0 {
		t.Errorf("the helper got guest=%v with a password, want a guest mount", spec.Guest)
	}
	var guest, hasPassword int
	if err := e.db.Read().QueryRow(`SELECT guest, password_sealed IS NOT NULL FROM shares WHERE id = ?`, guestID).Scan(&guest, &hasPassword); err != nil {
		t.Fatal(err)
	}
	if guest != 1 || hasPassword != 0 {
		t.Errorf("row guest=%d hasPassword=%d, want a guest row with no sealed password", guest, hasPassword)
	}
	if err := e.db.Read().QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 3 {
		t.Errorf("shares rows = %d after the guest saves, want 3", rows)
	}
}

// TestCheckLibraryFolderOnAShare: Check this folder takes a shareId and answers as it does for a
// folder on this computer, at the folder Add would use: the share's point.
func TestCheckLibraryFolderOnAShare(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")
	for name, content := range map[string]string{"one.mkv": "12345", "two.mp4": "123", "readme.txt": "hi"} {
		if err := os.WriteFile(filepath.Join(point, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("check share: %d %s", rec.Code, rec.Body)
	}
	var check struct {
		Videos    int   `json:"videos"`
		SizeBytes int64 `json:"sizeBytes"`
		Problems  []struct{ Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &check); err != nil {
		t.Fatal(err)
	}
	if check.Videos != 2 || check.SizeBytes != 8 || len(check.Problems) != 0 {
		t.Fatalf("check %+v; want 2 videos, 8 bytes, no problems", check)
	}
	// The same answer Add then gets: once a library watches the folder, the check says so.
	if rec := e.do(http.MethodPost, "/api/v2/libraries", `{"shareId":"1"}`, write(withSession(cookie)), false); rec.Code != http.StatusCreated {
		t.Fatalf("add library: %d %s", rec.Code, rec.Body)
	}
	rec = e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("watched check: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &check); err != nil {
		t.Fatal(err)
	}
	if len(check.Problems) != 1 || check.Problems[0].Code != "already_watched" {
		t.Fatalf("watched check %+v", check)
	}
}

// TestCheckLibraryFolderOnAShareUsesTheSharesSubfolder: the share's own folder is what is checked,
// and one the share no longer has is refused with the sentence Add uses.
func TestCheckLibraryFolderOnAShareUsesTheSharesSubfolder(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	point := mustAddShare(t, e, cookie, `\\nas\media\Films`, "viewer", "pw-1234-5678")

	rec := e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no folder named Films") {
		t.Fatalf("missing subfolder: %d %s", rec.Code, rec.Body)
	}
	if err := os.MkdirAll(filepath.Join(point, "Films"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(point, "Films", "one.mkv"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A video at the share's root is not in the subfolder: only the subfolder is checked.
	if err := os.WriteFile(filepath.Join(point, "root.mkv"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("subfolder check: %d %s", rec.Code, rec.Body)
	}
	var check struct {
		Videos    int   `json:"videos"`
		SizeBytes int64 `json:"sizeBytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &check); err != nil {
		t.Fatal(err)
	}
	if check.Videos != 1 || check.SizeBytes != 5 {
		t.Errorf("subfolder check %+v; want only the subfolder's video", check)
	}
}

// TestCheckLibraryFolderOnAShareRefusals: an unknown share is 404, a share that stayed down is 409
// with the helper's sentence, and a computer with no helper is 400 — the same answers Add gives.
func TestCheckLibraryFolderOnAShareRefusals(t *testing.T) {
	e := newEnv(t, true)
	cookie := e.setup()
	mustAddShare(t, e, cookie, `\\nas\media`, "viewer", "pw-1234-5678")

	rec := e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"9"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown share: %d %s", rec.Code, rec.Body)
	}
	if code, _, env := errorBody(t, rec); code != "not_found" || env["field"] != "shareId" {
		t.Fatalf("unknown share: %v", env)
	}

	const sentence = "The server did not answer. Check its address and try again."
	e.mounter.failOn("//nas/media", &share.MountError{Reason: share.ReasonUnreachable, Message: sentence})
	rec = e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusConflict {
		t.Fatalf("down share: %d %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "share_down") || !strings.Contains(body, sentence) {
		t.Fatalf("down share answer = %s", body)
	}

	e.mounter.heal()
	e.shares.HostMode(share.NoHelperReason)
	rec = e.do(http.MethodPost, "/api/v2/libraries/check", `{"shareId":"1"}`, write(withSession(cookie)), false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("host mode: %d %s", rec.Code, rec.Body)
	}
	if b := rec.Body.String(); !strings.Contains(b, "no share helper") || !strings.Contains(b, `"field":"shareId"`) {
		t.Fatalf("host mode answer = %s", b)
	}
}
