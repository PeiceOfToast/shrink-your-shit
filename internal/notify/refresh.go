// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
)

// refreshQueue is how many paths wait for their refresh. A full queue drops the path with a line in the log: a
// refresh is best effort, and a job never waits on one.
const refreshQueue = 64

// Refresher tells each enabled connection that a file changed: after a job replaces it, and after a trash restore puts
// it back. It runs beside the job, not in it. The bus hands it the events, a bounded queue holds the paths, and one
// worker calls the apps. A failed call never fails or slows a job.
type Refresher struct {
	Store *Store
	Bus   *events.Bus
	// Now is the clock for the failing times; nil means time.Now.
	Now   func() time.Time
	queue chan string
}

// NewRefresher makes a refresher over the store and the bus.
func NewRefresher(st *Store, bus *events.Bus) *Refresher {
	return &Refresher{Store: st, Bus: bus, queue: make(chan string, refreshQueue)}
}

func (r *Refresher) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Offer queues a changed file (a path on our side) without blocking. false means the queue was full and the path was
// dropped; the drop is logged.
func (r *Refresher) Offer(path string) bool {
	select {
	case r.queue <- path:
		return true
	default:
		if r.Bus != nil {
			_ = r.Bus.Emit(events.Event{Kind: events.KindWarning, Level: events.LevelWarn, Source: "integrations",
				Code: "refresh.dropped", Message: "The apps were busy, so a refresh was skipped for " + path + "."})
		}
		return false
	}
}

// Run listens on the bus for a replaced or restored file and works the queue until ctx is done. A subscriber the bus
// drops for falling behind is replaced, so a burst never ends refreshes for good.
//
// Run returns only after its worker has stopped, so once Run is done nothing touches the store or the apps.
func (r *Refresher) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.work(ctx)
	}()
	defer wg.Wait()
	for {
		ch, cancel := r.Bus.Subscribe(events.Filter{})
		closed := r.listen(ctx, ch)
		cancel()
		if !closed || ctx.Err() != nil || r.Bus.Closed() {
			return
		}
	}
}

// listen takes the changed files from the bus until ch closes; it answers whether the close was the bus's.
func (r *Refresher) listen(ctx context.Context, ch <-chan events.Event) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case ev, ok := <-ch:
			if !ok {
				return true
			}
			if ev.Kind != events.KindMove && ev.Kind != events.KindRestored {
				continue
			}
			if to, ok := ev.Data["to"].(string); ok && to != "" {
				r.Offer(to)
			}
		}
	}
}

func (r *Refresher) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-r.queue:
			r.RefreshFile(ctx, p)
		}
	}
}

// RefreshFile tells every enabled connection whose mapping covers the file, and records each answer. A connection
// that holds no such file is not told and is not recorded.
func (r *Refresher) RefreshFile(ctx context.Context, ours string) {
	rows, err := r.Store.enabledIntegrations(ctx)
	if err != nil {
		return
	}
	for _, row := range rows {
		theirs, ok := fromOurs(ours, row.PathMappings)
		if !ok {
			continue
		}
		key, err := r.Store.integrationKey(row.apiKey)
		if err != nil {
			continue
		}
		msg, good, held := refreshOne(ctx, row.Kind, strings.TrimRight(row.URL, "/"), key, theirs)
		if !held {
			continue
		}
		r.record(ctx, row.Integration, good, msg)
	}
}

// record writes the last answer. The failing state is read in the same transaction, so one event goes when an instance
// starts failing (its first failure) and one when it recovers, never one per call.
func (r *Refresher) record(ctx context.Context, it Integration, good bool, msg string) {
	now := r.now()
	var was bool
	err := r.Store.db.Tx(ctx, func(tx *sql.Tx) error {
		var cur sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT failing_since FROM integrations WHERE id = ?`, it.ID).Scan(&cur); err != nil {
			return err
		}
		was = cur.Valid
		fs := sql.NullInt64{}
		if !good {
			fs = sql.NullInt64{Int64: now.UnixMilli(), Valid: true}
			if cur.Valid {
				fs = cur // keep the time the streak began
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE integrations SET last_ok = ?, last_message = ?, last_at = ?, failing_since = ?
			WHERE id = ?`, boolInt(good), msg, now.UnixMilli(), fs, it.ID)
		return err
	})
	if err != nil {
		return
	}
	switch {
	case !good && !was:
		r.emit(events.LevelWarn, events.KindWarning, "integration.failing", it, msg)
	case good && was:
		r.emit(events.LevelInfo, events.KindNote, "integration.recovered", it, KindLabel(it.Kind)+" answers again.")
	}
}

func (r *Refresher) emit(level events.Level, kind events.Kind, code string, it Integration, msg string) {
	if r.Bus == nil {
		return
	}
	_ = r.Bus.Emit(events.Event{Kind: kind, Level: level, Source: "integrations", Code: code,
		Message: it.Name + ": " + msg})
}

// refreshOne calls one app about one file on its side. held false means the app has no series, movie, section or
// library for it, so it is not told at all.
func refreshOne(ctx context.Context, kind, base, key, theirs string) (msg string, good, held bool) {
	dir := parentOf(theirs)
	label := KindLabel(kind)
	switch kind {
	case KindSonarr, KindRadarr:
		listPath, idField, cmd, idKey := "/api/v3/series", "id", "RescanSeries", "seriesId"
		if kind == KindRadarr {
			listPath, cmd, idKey = "/api/v3/movie", "RescanMovie", "movieId"
		}
		body, st, err := call(ctx, base, listPath, map[string]string{"X-Api-Key": key})
		if m, bad := failure(label, "API key", st, err, base); bad {
			return m, false, true
		}
		var items []map[string]any
		if json.Unmarshal(body, &items) != nil {
			return label + " answered, but not in the form the app uses.", false, true
		}
		for _, it := range items {
			p, _ := it["path"].(string)
			if p == "" || !under(dir, p) {
				continue
			}
			id, ok := it[idField].(float64)
			if !ok {
				continue
			}
			payload, _ := json.Marshal(map[string]any{"name": cmd, idKey: int64(id)})
			_, st, err := callJSON(ctx, http.MethodPost, base, "/api/v3/command", map[string]string{"X-Api-Key": key}, payload)
			if m, bad := failure(label, "API key", st, err, base); bad {
				return m, false, true
			}
			title, _ := it["title"].(string)
			return label + " rescanned " + title + ".", true, true
		}
		return "", false, false
	case KindPlex:
		body, st, err := call(ctx, base, "/library/sections", map[string]string{"X-Plex-Token": key})
		if m, bad := failure(label, "token", st, err, base); bad {
			return m, false, true
		}
		var sections struct {
			Directories []struct {
				Key       string `xml:"key,attr"`
				Title     string `xml:"title,attr"`
				Locations []struct {
					Path string `xml:"path,attr"`
				} `xml:"Location"`
			} `xml:"Directory"`
		}
		if xml.Unmarshal(body, &sections) != nil {
			return label + " answered, but not in the form the app uses.", false, true
		}
		for _, d := range sections.Directories {
			for _, l := range d.Locations {
				if !under(dir, l.Path) {
					continue
				}
				q := url.Values{"path": {dir}}
				_, st, err := call(ctx, base, "/library/sections/"+url.PathEscape(d.Key)+"/refresh?"+q.Encode(),
					map[string]string{"X-Plex-Token": key})
				if m, bad := failure(label, "token", st, err, base); bad {
					return m, false, true
				}
				return "Told Plex (" + d.Title + ") to scan the folder.", true, true
			}
		}
		return "", false, false
	case KindJellyfin:
		payload, _ := json.Marshal(map[string]any{"Updates": []map[string]string{{"Path": theirs, "UpdateType": "Modified"}}})
		hdr := map[string]string{"Authorization": `MediaBrowser Token="` + key + `"`}
		_, st, err := callJSON(ctx, http.MethodPost, base, "/Library/Media/Updated", hdr, payload)
		if m, bad := failure(label, "API key", st, err, base); bad {
			return m, false, true
		}
		return "Told Jellyfin about the file.", true, true
	}
	return "", false, false
}

// callJSON makes one request with a JSON body. Redirects are not followed, as with call.
func callJSON(ctx context.Context, method, base, path string, headers map[string]string, body []byte) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return out, resp.StatusCode, err
}

// fromOurs maps a file on our side to the app's side by the longest mapping whose folder on our side holds it.
func fromOurs(p string, mappings []PathMapping) (string, bool) {
	best := -1
	var out string
	np := norm(p)
	for _, m := range mappings {
		if !under(p, m.OurPath) {
			continue
		}
		pre := norm(m.OurPath)
		if len(pre) > best {
			best = len(pre)
			// A folder typed with a trailing separator (D:\tv\) joins without doubling it.
			out = strings.TrimRight(m.TheirPath, `/\`) + withSeparators(m.TheirPath, restOf(np, pre))
		}
	}
	return out, best >= 0
}

// parentOf is the folder a path sits in: the part before its last separator, a slash or a backslash, so a Windows file's
// folder is found as well as a Unix one.
func parentOf(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i > 0 {
		return p[:i]
	}
	return p
}
