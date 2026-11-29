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

	"github.com/PeiceOfToast/shrink-your-shit/internal/settings"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// The two target kinds the page offers.
const (
	KindWebhook = "webhook"
	KindDiscord = "discord"
)

// Event is one event a target can be subscribed to (GET /notifications/events, the page's list).
type Event struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Events is the whole list, in the page's order: the events the app can send today. A code the app
// has no signal for is not offered, so the page cannot promise a subscription that never fires.
// Adding one here is the second half of giving it a signal; the first half is EventCode for a bus
// event, or the summary's own sender for batch.finished.
var Events = []Event{
	{Code: "job.failed", Name: "A job failed"},
	{Code: "job.done", Name: "A job finished"},
	{Code: "share.down", Name: "A share dropped"},
	{Code: "health.failed", Name: "A health check failed"},
	{Code: "batch.finished", Name: "A summary of finished jobs"},
}

// knownEvent says whether code is one the page offers.
func knownEvent(code string) bool {
	for _, e := range Events {
		if e.Code == code {
			return true
		}
	}
	return false
}

// eventName is the page's name for an event code.
func eventName(code string) string {
	for _, e := range Events {
		if e.Code == code {
			return e.Name
		}
	}
	return code
}

// Refusal is a check that refused a change: the page shows the message under the field.
type Refusal struct {
	Code    string
	Message string
	Field   string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Field + ": " + r.Message }

// AsRefusal returns the refusal in err, if err is one.
func AsRefusal(err error) (*Refusal, bool) {
	var r *Refusal
	if errors.As(err, &r) {
		return r, true
	}
	return nil, false
}

func refuse(field, code, message string) error {
	return &Refusal{Code: code, Message: message, Field: field}
}

// ErrNotFound is a target id the table does not hold. The api answers 404 not_found.
var ErrNotFound = errors.New("notify: no target with that id")

// Summary is when a summary of finished work is sent. It is stored with the targets; Digest sends
// what it names.
type Summary struct {
	Mode string `json:"mode"`
	At   string `json:"at"`
}

// DefaultSummary is the page's opening value.
var DefaultSummary = Summary{Mode: "drained", At: "09:00"}

// The app_settings keys this package keeps, beside the targets table.
const (
	summaryKey  = "notifications.summary"
	linkBaseKey = "notifications.linkBase"
)

// Result is the last send's outcome, shown under a target.
type Result struct {
	OK      bool
	Message string
	At      time.Time
}

// Target is one notification target as the page reads it. The address is never here in full: URL is
// the masked form and the sealed address stays in the store.
type Target struct {
	ID           string
	Name         string
	Kind         string
	URL          string // masked, for the page
	Enabled      bool
	Events       []string
	LastResult   *Result
	FailingSince *time.Time
}

// NewTarget is what POST /notifications/targets sends.
type NewTarget struct {
	Name    string
	Kind    string
	URL     string
	Enabled *bool
	Events  []string
}

// Patch is what PATCH /notifications/targets/{id} sends: a nil field keeps the saved value. Events
// nil keeps them; an empty list clears them.
type Patch struct {
	Name    *string
	Kind    *string
	URL     *string
	Enabled *bool
	Events  []string
}

// Sealer seals and opens a target's address under the data folder's key. *system.Access is one.
type Sealer interface {
	Seal(plain []byte) ([]byte, error)
	Unseal(sealed []byte) ([]byte, error)
}

// Store reads and writes the notification targets and their settings.
type Store struct {
	db     *store.DB
	sealer Sealer
	// Now is the clock the rows' times come from; nil means time.Now.
	Now func() time.Time
	// NewID makes a new target's id; nil means eight random bytes as hex.
	NewID func() string
}

// Open reads and writes the targets in db, sealing each address with sealer.
func Open(db *store.DB, sealer Sealer) *Store {
	return &Store{db: db, sealer: sealer, Now: time.Now}
}

func (s *Store) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) newID() string {
	if s.NewID != nil {
		return s.NewID()
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is not something to work around: the id only has to be unique.
		return fmt.Sprintf("t-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Settings answers the summary and the app's address for links. The link base is nil when the person
// has not set one, which sends names only. An unreadable stored value falls back to the opening one
// rather than failing the page.
func (s *Store) Settings(ctx context.Context) (Summary, *string, error) {
	summary := settings.Get(ctx, s.db, summaryKey, DefaultSummary)
	if checkSummary(&summary) != nil {
		summary = DefaultSummary
	}
	link := settings.Get[*string](ctx, s.db, linkBaseKey, nil)
	if checkLinkBase(link) != nil {
		link = nil
	}
	return summary, link, nil
}

// SaveSettings writes the summary and the link base in one transaction. A nil summary or a nil
// linkBase keeps the stored value; setLink says whether linkBase was in the body at all (so nil
// clears it). A refusal saves nothing.
func (s *Store) SaveSettings(ctx context.Context, summary *Summary, linkBase *string, setLink bool) (Summary, *string, error) {
	if summary != nil {
		if err := checkSummary(summary); err != nil {
			return Summary{}, nil, err
		}
	}
	if setLink {
		if err := checkLinkBase(linkBase); err != nil {
			return Summary{}, nil, err
		}
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if summary != nil {
			if err := putJSON(ctx, tx, summaryKey, summary); err != nil {
				return err
			}
		}
		if setLink {
			if err := putJSON(ctx, tx, linkBaseKey, linkBase); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Summary{}, nil, fmt.Errorf("save the notification settings: %w", err)
	}
	return s.Settings(ctx)
}

func putJSON(ctx context.Context, tx *sql.Tx, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO app_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(raw))
	return err
}

// checkSummary refuses a mode the page does not offer, and a time that is not HH:MM on a 24-hour
// clock. Only daily and weekly read the time, so an unread one cannot block a save: a person who
// typed a time and then chose Off keeps their choice, and the time field is there when they come
// back to Daily. The length and colon are checked too: time.Parse takes "8:00", and the page's hint
// asks for a leading zero.
func checkSummary(sum *Summary) error {
	switch sum.Mode {
	case "off", "drained", "daily", "weekly":
	default:
		return refuse("summary.mode", "invalid_setting", "Pick when the summary is sent.")
	}
	if sum.Mode != "daily" && sum.Mode != "weekly" {
		return nil
	}
	if len(sum.At) != len("15:04") || sum.At[2] != ':' {
		return refuse("summary.at", "invalid_setting", "Use a time like 08:00.")
	}
	if _, err := time.Parse("15:04", sum.At); err != nil {
		return refuse("summary.at", "invalid_setting", "Use a time like 08:00.")
	}
	return nil
}

// checkLinkBase refuses an address that is not an http(s) URL with a host. nil clears it.
func checkLinkBase(link *string) error {
	if link == nil {
		return nil
	}
	if _, err := parseAddress(*link); err != nil {
		return refuse("linkBase", "invalid_url", "Start the address with http:// or https://.")
	}
	return nil
}

// parseAddress checks the address a person typed: http or https, with a host.
func parseAddress(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("not an http or https address with a host")
	}
	return u, nil
}

// masked hides everything after the host, so the page can show which webhook a target is without
// giving away the part that makes it work.
func masked(raw string) string {
	u, err := parseAddress(raw)
	if err != nil {
		return "…"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// checkTarget validates a target's fields after a create or a patch has merged them.
func checkTarget(kind, address string, events []string) error {
	if kind != KindWebhook && kind != KindDiscord {
		return refuse("kind", "invalid_kind", "Pick a webhook or Discord.")
	}
	if _, err := parseAddress(address); err != nil {
		return refuse("url", "invalid_url", "Start the address with http:// or https://.")
	}
	for _, code := range events {
		if !knownEvent(code) {
			return refuse("events", "invalid_event", "That event isn't one this app sends.")
		}
	}
	return nil
}

// Check says whether a kind and an address make a usable target, for a Test that saves nothing.
func Check(kind, address string) error {
	return checkTarget(kind, strings.TrimSpace(address), nil)
}

// RecordTest keeps a Test's result as the target's lastResult: for a saved target, a Test is the
// last thing that happened to it.
func (s *Store) RecordTest(ctx context.Context, id string, ok bool, message string) error {
	return s.record(ctx, id, ok, message, s.clock())
}

// Address answers a saved target's kind and its plain address, for sending a Test. The page never
// reads the plain address: this is the one route that uses it without a delivery.
func (s *Store) Address(ctx context.Context, id string) (kind, address string, err error) {
	sv, err := s.open(ctx, id)
	if err != nil {
		return "", "", err
	}
	return sv.Kind, sv.URL, nil
}

// targetColumns is the SELECT list every target read uses.
const targetColumns = `id, name, kind, url_sealed, enabled, events, last_ok, last_message, last_at, failing_since`

// scanTarget reads one row: the masked address is made by opening the sealed one here, and the plain
// address is dropped at once.
func (s *Store) scanTarget(row interface{ Scan(...any) error }) (Target, error) {
	var (
		t       Target
		sealed  []byte
		enabled int
		events  string
		lastOK  sql.NullInt64
		lastMsg string
		lastAt  sql.NullInt64
		failing sql.NullInt64
	)
	if err := row.Scan(&t.ID, &t.Name, &t.Kind, &sealed, &enabled, &events,
		&lastOK, &lastMsg, &lastAt, &failing); err != nil {
		return Target{}, err
	}
	t.Enabled = enabled != 0
	t.Events = stringList(events)
	if plain, err := s.sealer.Unseal(sealed); err == nil {
		t.URL = masked(string(plain))
	} else {
		t.URL = "…"
	}
	if lastOK.Valid {
		t.LastResult = &Result{OK: lastOK.Int64 != 0, Message: lastMsg, At: time.Unix(lastAt.Int64, 0).UTC()}
	}
	if failing.Valid {
		at := time.Unix(failing.Int64, 0).UTC()
		t.FailingSince = &at
	}
	return t, nil
}

// stringList reads an events column, never returning nil for the page.
func stringList(raw string) []string {
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []string{}
	}
	return out
}

// List answers the targets in the order they were made.
func (s *Store) List(ctx context.Context) ([]Target, error) {
	rows, err := s.db.Read().QueryContext(ctx, `SELECT `+targetColumns+`
		FROM notify_targets ORDER BY created, id`)
	if err != nil {
		return nil, fmt.Errorf("read the notification targets: %w", err)
	}
	defer rows.Close()
	out := []Target{}
	for rows.Next() {
		t, err := s.scanTarget(rows)
		if err != nil {
			return nil, fmt.Errorf("read a notification target: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Get answers one target by id.
func (s *Store) Get(ctx context.Context, id string) (Target, error) {
	row := s.db.Read().QueryRowContext(ctx, `SELECT `+targetColumns+` FROM notify_targets WHERE id = ?`, id)
	t, err := s.scanTarget(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("read the notification target: %w", err)
	}
	return t, nil
}

// Create saves a new target, sealing its address, and answers it as the page reads it.
func (s *Store) Create(ctx context.Context, in NewTarget) (Target, error) {
	events := in.Events
	if events == nil {
		events = []string{}
	}
	address := strings.TrimSpace(in.URL)
	if err := checkTarget(in.Kind, address, events); err != nil {
		return Target{}, err
	}
	sealed, err := s.sealer.Seal([]byte(address))
	if err != nil {
		return Target{}, fmt.Errorf("seal the target's address: %w", err)
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		return Target{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		if in.Kind == KindDiscord {
			name = "Discord"
		} else {
			name = "Webhook"
		}
	}
	enabled := 1
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	id := s.newID()
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_targets
			(id, name, kind, url_sealed, enabled, events, created) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, name, in.Kind, sealed, enabled, string(rawEvents), s.clock().Unix())
		return err
	})
	if err != nil {
		return Target{}, fmt.Errorf("save the notification target: %w", err)
	}
	return s.Get(ctx, id)
}

// Patch changes a saved target's fields. An address given here is sealed afresh; leaving it out
// keeps the saved one. The page reads the target back with its address masked.
func (s *Store) Patch(ctx context.Context, id string, p Patch) (Target, error) {
	var (
		name     string
		kind     string
		sealed   []byte
		enabled  int
		rawEvent string
	)
	err := s.db.Read().QueryRowContext(ctx, `SELECT name, kind, url_sealed, enabled, events
		FROM notify_targets WHERE id = ?`, id).Scan(&name, &kind, &sealed, &enabled, &rawEvent)
	if errors.Is(err, sql.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("read the notification target: %w", err)
	}
	events := stringList(rawEvent)
	plain, err := s.sealer.Unseal(sealed)
	if err != nil {
		return Target{}, fmt.Errorf("open the target's address: %w", err)
	}
	if p.Name != nil {
		if n := strings.TrimSpace(*p.Name); n != "" {
			name = n
		}
	}
	if p.Kind != nil {
		kind = *p.Kind
	}
	address := string(plain)
	if p.URL != nil {
		address = strings.TrimSpace(*p.URL)
	}
	if p.Events != nil {
		events = p.Events
	}
	if err := checkTarget(kind, address, events); err != nil {
		return Target{}, err
	}
	if p.URL != nil {
		if sealed, err = s.sealer.Seal([]byte(address)); err != nil {
			return Target{}, fmt.Errorf("seal the target's address: %w", err)
		}
	}
	if p.Enabled != nil {
		enabled = 0
		if *p.Enabled {
			enabled = 1
		}
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		return Target{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notify_targets SET name = ?, kind = ?, url_sealed = ?,
			enabled = ?, events = ? WHERE id = ?`, name, kind, sealed, enabled, string(rawEvents), id)
		return err
	})
	if err != nil {
		return Target{}, fmt.Errorf("save the notification target: %w", err)
	}
	return s.Get(ctx, id)
}

// Delete removes a target. Deleting one that is not there is ErrNotFound.
func (s *Store) Delete(ctx context.Context, id string) error {
	var gone bool
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM notify_targets WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		gone = n > 0
		return nil
	})
	if err != nil {
		return fmt.Errorf("delete the notification target: %w", err)
	}
	if !gone {
		return ErrNotFound
	}
	return nil
}

// saved is a target's address opened for sending: the only place the plain address is read.
type saved struct {
	Kind    string
	URL     string
	Enabled bool
	Events  []string
}

// open reads one target for sending.
func (s *Store) open(ctx context.Context, id string) (saved, error) {
	var (
		sv      saved
		sealed  []byte
		enabled int
		events  string
	)
	err := s.db.Read().QueryRowContext(ctx, `SELECT kind, url_sealed, enabled, events
		FROM notify_targets WHERE id = ?`, id).Scan(&sv.Kind, &sealed, &enabled, &events)
	if errors.Is(err, sql.ErrNoRows) {
		return saved{}, ErrNotFound
	}
	if err != nil {
		return saved{}, fmt.Errorf("read the notification target: %w", err)
	}
	plain, err := s.sealer.Unseal(sealed)
	if err != nil {
		return saved{}, fmt.Errorf("open the target's address: %w", err)
	}
	sv.URL = string(plain)
	sv.Enabled = enabled != 0
	sv.Events = stringList(events)
	return sv, nil
}

// record saves what a send did: the last result always, and failingSince when three sends in a row
// have failed (dated from the first of them). A success clears the streak.
func (s *Store) record(ctx context.Context, id string, ok bool, message string, at time.Time) error {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if ok {
			_, err := tx.ExecContext(ctx, `UPDATE notify_targets SET last_ok = 1, last_message = ?,
				last_at = ?, fails = 0, first_fail_at = NULL, failing_since = NULL WHERE id = ?`,
				message, at.Unix(), id)
			return err
		}
		var fails int
		var first sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT fails, first_fail_at FROM notify_targets WHERE id = ?`,
			id).Scan(&fails, &first); err != nil {
			return err
		}
		fails++
		firstAt := at.Unix()
		if first.Valid {
			firstAt = first.Int64
		}
		var failing any
		if fails >= failAfter {
			failing = firstAt
		}
		_, err := tx.ExecContext(ctx, `UPDATE notify_targets SET last_ok = 0, last_message = ?,
			last_at = ?, fails = ?, first_fail_at = ?, failing_since = COALESCE(?, failing_since) WHERE id = ?`,
			message, at.Unix(), fails, firstAt, failing, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("record the send: %w", err)
	}
	return nil
}

// failAfter is how many sends in a row must fail before the page says a target is failing.
const failAfter = 3
