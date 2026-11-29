// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Kinds an integration can be. The page names them in this order.
const (
	KindSonarr   = "sonarr"
	KindRadarr   = "radarr"
	KindPlex     = "plex"
	KindJellyfin = "jellyfin"
)

// KindLabel is the name a kind has on the page, and the default name of a new instance.
func KindLabel(kind string) string {
	switch kind {
	case KindSonarr:
		return "Sonarr"
	case KindRadarr:
		return "Radarr"
	case KindPlex:
		return "Plex"
	case KindJellyfin:
		return "Jellyfin"
	}
	return ""
}

// ErrIntegrationNotFound is an id with no instance behind it.
var ErrIntegrationNotFound = errors.New("notify: no integration with that id")

// InvalidIntegration is a refusal the page explains: the code, and the field it belongs to.
type InvalidIntegration struct {
	Code    string
	Field   string
	Message string
}

func (e InvalidIntegration) Error() string { return e.Code + ": " + e.Field + ": " + e.Message }

// PathMapping says that a folder on the app's machine is the same folder as ours. Both sides are absolute.
type PathMapping struct {
	TheirPath string `json:"theirPath"`
	OurPath   string `json:"ourPath"`
}

// Integration is one connection as the page shows it. The key is never in it: only whether one is saved.
type Integration struct {
	ID           string
	Kind         string
	Name         string
	URL          string
	HasKey       bool
	PathMappings []PathMapping
	Enabled      bool
	LastOK       *bool
	LastMessage  string
	LastAt       *time.Time
	FailingSince *time.Time
}

// NewIntegration is a create: a key is required, the name defaults to the kind's label, and enabled defaults to true.
type NewIntegration struct {
	Kind         string
	Name         string
	URL          string
	APIKey       string
	PathMappings []PathMapping
	Enabled      *bool
}

// IntegrationPatch changes any of its fields. An absent APIKey keeps the saved key.
type IntegrationPatch struct {
	Name         *string
	URL          *string
	APIKey       *string
	PathMappings *[]PathMapping
	Enabled      *bool
}

type integrationRow struct {
	Integration
	apiKey []byte
}

// ValidKind, ValidURL and ValidMappings are the checks Create and Update make; the page's refusals are their codes.
func checkKind(kind string) error {
	if KindLabel(kind) == "" {
		return InvalidIntegration{Code: "invalid_kind", Field: "kind", Message: "Pick Sonarr, Radarr, Plex or Jellyfin."}
	}
	return nil
}

func checkURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return InvalidIntegration{Code: "invalid_url", Field: "url", Message: "Use an address that starts with http:// or https:// and names a host."}
	}
	return nil
}

func checkMappings(ms []PathMapping) error {
	for _, m := range ms {
		if !absolutePath(m.TheirPath) || !absolutePath(m.OurPath) {
			return InvalidIntegration{Code: "invalid_mapping", Field: "pathMappings",
				Message: "Each mapping needs an absolute folder on both sides."}
		}
	}
	return nil
}

// absolutePath is a rooted path, or a Windows drive path.
func absolutePath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func newIntegrationID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("i-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// ListIntegrations is every instance, oldest first, with its key only as HasKey.
func (s *Store) ListIntegrations(ctx context.Context) ([]Integration, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT id, kind, name, url, key_sealed, mappings, enabled, last_ok,
		last_message, last_at, failing_since FROM integrations ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Integration{}
	for rows.Next() {
		r, err := s.scanIntegration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Integration)
	}
	return out, rows.Err()
}

// enabledIntegrations is every instance that is switched on, with its key, for the refresher.
func (s *Store) enabledIntegrations(ctx context.Context) ([]integrationRow, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT id, kind, name, url, key_sealed, mappings, enabled, last_ok,
		last_message, last_at, failing_since FROM integrations WHERE enabled = 1 ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []integrationRow
	for rows.Next() {
		r, err := s.scanIntegration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetIntegration is one instance by id, or ErrIntegrationNotFound.
func (s *Store) GetIntegration(ctx context.Context, id string) (Integration, error) {
	r, err := s.integrationRowOf(ctx, id)
	if err != nil {
		return Integration{}, err
	}
	return r.Integration, nil
}

func (s *Store) integrationRowOf(ctx context.Context, id string) (integrationRow, error) {
	row := s.db.Read().QueryRowContext(ctx, `SELECT id, kind, name, url, key_sealed, mappings, enabled, last_ok,
		last_message, last_at, failing_since FROM integrations WHERE id = ?`, id)
	r, err := s.scanIntegration(row)
	if errors.Is(err, sql.ErrNoRows) {
		return integrationRow{}, ErrIntegrationNotFound
	}
	return r, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanIntegration(sc rowScanner) (integrationRow, error) {
	var r integrationRow
	var mappings string
	var enabled int
	var lastOK sql.NullInt64
	var lastAt, failingSince sql.NullInt64
	if err := sc.Scan(&r.ID, &r.Kind, &r.Name, &r.URL, &r.apiKey, &mappings, &enabled, &lastOK, &r.LastMessage,
		&lastAt, &failingSince); err != nil {
		return integrationRow{}, err
	}
	r.HasKey = len(r.apiKey) > 0
	r.Enabled = enabled != 0
	r.PathMappings = []PathMapping{}
	if err := json.Unmarshal([]byte(mappings), &r.PathMappings); err != nil {
		return integrationRow{}, fmt.Errorf("read the mappings of %s: %w", r.ID, err)
	}
	if lastOK.Valid {
		ok := lastOK.Int64 != 0
		r.LastOK = &ok
	}
	if lastAt.Valid {
		t := time.UnixMilli(lastAt.Int64)
		r.LastAt = &t
	}
	if failingSince.Valid {
		t := time.UnixMilli(failingSince.Int64)
		r.FailingSince = &t
	}
	return r, nil
}

// CreateIntegration saves a new instance. The key is sealed before it is written.
func (s *Store) CreateIntegration(ctx context.Context, in NewIntegration) (Integration, error) {
	if err := checkKind(in.Kind); err != nil {
		return Integration{}, err
	}
	if err := checkURL(in.URL); err != nil {
		return Integration{}, err
	}
	if strings.TrimSpace(in.APIKey) == "" {
		return Integration{}, InvalidIntegration{Code: "missing_key", Field: "apiKey", Message: "Enter the app's key."}
	}
	if err := checkMappings(in.PathMappings); err != nil {
		return Integration{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = KindLabel(in.Kind)
	}
	enabled := in.Enabled == nil || *in.Enabled
	sealed, err := s.sealer.Seal([]byte(strings.TrimSpace(in.APIKey)))
	if err != nil {
		return Integration{}, fmt.Errorf("seal the key: %w", err)
	}
	mappings := in.PathMappings
	if mappings == nil {
		mappings = []PathMapping{}
	}
	raw, err := json.Marshal(mappings)
	if err != nil {
		return Integration{}, err
	}
	id := newIntegrationID()
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO integrations (id, kind, name, url, key_sealed, mappings, enabled, created)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, in.Kind, name, strings.TrimSpace(in.URL), sealed, string(raw),
			boolInt(enabled), s.clock().UnixMilli())
		return err
	}); err != nil {
		return Integration{}, err
	}
	return s.GetIntegration(ctx, id)
}

// UpdateIntegration changes the fields a patch names. An absent or empty APIKey keeps the saved key.
func (s *Store) UpdateIntegration(ctx context.Context, id string, p IntegrationPatch) (Integration, error) {
	cur, err := s.integrationRowOf(ctx, id)
	if err != nil {
		return Integration{}, err
	}
	name, u, enabled, mappings := cur.Name, cur.URL, cur.Enabled, cur.PathMappings
	key := cur.apiKey
	if p.Name != nil {
		if n := strings.TrimSpace(*p.Name); n != "" {
			name = n
		}
	}
	if p.URL != nil {
		if err := checkURL(*p.URL); err != nil {
			return Integration{}, err
		}
		u = strings.TrimSpace(*p.URL)
	}
	if p.APIKey != nil && strings.TrimSpace(*p.APIKey) != "" {
		sealed, err := s.sealer.Seal([]byte(strings.TrimSpace(*p.APIKey)))
		if err != nil {
			return Integration{}, fmt.Errorf("seal the key: %w", err)
		}
		key = sealed
	}
	if p.PathMappings != nil {
		if err := checkMappings(*p.PathMappings); err != nil {
			return Integration{}, err
		}
		mappings = *p.PathMappings
	}
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	if mappings == nil {
		mappings = []PathMapping{}
	}
	raw, err := json.Marshal(mappings)
	if err != nil {
		return Integration{}, err
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE integrations SET name = ?, url = ?, key_sealed = ?, mappings = ?, enabled = ?
			WHERE id = ?`, name, u, key, string(raw), boolInt(enabled), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrIntegrationNotFound
		}
		return nil
	}); err != nil {
		return Integration{}, err
	}
	return s.GetIntegration(ctx, id)
}

// DeleteIntegration removes an instance. A second delete is ErrIntegrationNotFound.
func (s *Store) DeleteIntegration(ctx context.Context, id string) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM integrations WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrIntegrationNotFound
		}
		return nil
	})
}

// integrationKey opens a saved key, for a Test by id. It is never returned to the page.
func (s *Store) integrationKey(sealed []byte) (string, error) {
	plain, err := s.sealer.Unseal(sealed)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
