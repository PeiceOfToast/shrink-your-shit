// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/PeiceOfToast/shrink-your-shit/internal/events"
	"github.com/PeiceOfToast/shrink-your-shit/internal/notify"
)

// notifyResultJSON is a target's last send as the page shows it.
type notifyResultJSON struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	At      string `json:"at"`
}

// notifyTargetJSON is one target. The address is urlShown, the masked form: the full one is
// write-only and never leaves the server.
type notifyTargetJSON struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	URLShown     string            `json:"urlShown"`
	Enabled      bool              `json:"enabled"`
	Events       []string          `json:"events"`
	LastResult   *notifyResultJSON `json:"lastResult"`
	FailingSince *string           `json:"failingSince"`
}

// notificationsJSON is GET /notifications: the whole page.
type notificationsJSON struct {
	Targets  []notifyTargetJSON `json:"targets"`
	Summary  notify.Summary     `json:"summary"`
	LinkBase *string            `json:"linkBase"`
}

// targetJSON makes a target's page shape.
func targetJSON(t notify.Target) notifyTargetJSON {
	out := notifyTargetJSON{
		ID: t.ID, Name: t.Name, Kind: t.Kind, URLShown: t.URL,
		Enabled: t.Enabled, Events: t.Events,
	}
	if out.Events == nil {
		out.Events = []string{}
	}
	if t.LastResult != nil {
		out.LastResult = &notifyResultJSON{
			OK: t.LastResult.OK, Message: t.LastResult.Message, At: utcJSON(t.LastResult.At),
		}
	}
	if t.FailingSince != nil {
		at := utcJSON(*t.FailingSince)
		out.FailingSince = &at
	}
	return out
}

// notificationsPage reads the page's whole answer.
func (s *Server) notificationsPage(r *http.Request, nt *notify.Store) (notificationsJSON, error) {
	ctx := r.Context()
	summary, link, err := nt.Settings(ctx)
	if err != nil {
		return notificationsJSON{}, err
	}
	targets, err := nt.List(ctx)
	if err != nil {
		return notificationsJSON{}, err
	}
	page := notificationsJSON{Targets: make([]notifyTargetJSON, 0, len(targets)), Summary: summary, LinkBase: link}
	for _, t := range targets {
		page.Targets = append(page.Targets, targetJSON(t))
	}
	return page, nil
}

// notify writes the refusal a change got: a check is 400 with its code and field, a missing target is
// 404, and anything else is the server's own failure.
func writeNotifyError(w http.ResponseWriter, err error) {
	if r, ok := notify.AsRefusal(err); ok {
		writeError(w, http.StatusBadRequest, r.Code, r.Message, r.Field, 0)
		return
	}
	if errors.Is(err, notify.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "That target doesn't exist any more.", "", 0)
		return
	}
	internalError(w)
}

// getNotifications is GET /notifications (page 11).
func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	page, err := s.notificationsPage(r, rs.Notify)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// patchNotifications is PATCH /notifications: the summary and the link base, each only when the body
// has it. linkBase null clears it (messages then carry names only).
func (s *Server) patchNotifications(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	var body struct {
		Summary  *notify.Summary `json:"summary"`
		LinkBase json.RawMessage `json:"linkBase"`
	}
	if !decode(w, r, &body) {
		return
	}
	var (
		link    *string
		setLink = body.LinkBase != nil
	)
	if setLink {
		var value *string
		if err := json.Unmarshal(body.LinkBase, &value); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_url", "Start the address with http:// or https://.", "linkBase", 0)
			return
		}
		if value != nil && *value != "" {
			link = value
		}
	}
	if _, _, err := rs.Notify.SaveSettings(r.Context(), body.Summary, link, setLink); err != nil {
		writeNotifyError(w, err)
		return
	}
	// The notifications section was saved (live-events-api.md v4).
	s.changed(rs, events.KindSettingsChanged, "notifications")
	page, err := s.notificationsPage(r, rs.Notify)
	if err != nil {
		internalError(w)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// getNotifyEvents is GET /notifications/events: the events a target can be subscribed to.
func (s *Server) getNotifyEvents(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, notify.Events)
}

// postNotifyTarget is POST /notifications/targets: make a target.
func (s *Server) postNotifyTarget(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	var body struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		URL     string   `json:"url"`
		Enabled *bool    `json:"enabled"`
		Events  []string `json:"events"`
	}
	if !decode(w, r, &body) {
		return
	}
	t, err := rs.Notify.Create(r.Context(), notify.NewTarget{
		Name: body.Name, Kind: body.Kind, URL: body.URL, Enabled: body.Enabled, Events: body.Events,
	})
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	s.notifyTargetChanged(rs, t.ID)
	writeJSON(w, http.StatusCreated, targetJSON(t))
}

// patchNotifyTarget is PATCH /notifications/targets/{id}: any field, each only when the body has it.
// Leaving url out keeps the saved address.
func (s *Server) patchNotifyTarget(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Which target?", "", 0)
		return
	}
	var body struct {
		Name    *string   `json:"name"`
		Kind    *string   `json:"kind"`
		URL     *string   `json:"url"`
		Enabled *bool     `json:"enabled"`
		Events  *[]string `json:"events"`
	}
	if !decode(w, r, &body) {
		return
	}
	patch := notify.Patch{Name: body.Name, Kind: body.Kind, URL: body.URL, Enabled: body.Enabled}
	if body.Events != nil {
		patch.Events = *body.Events
		if patch.Events == nil {
			patch.Events = []string{}
		}
	}
	t, err := rs.Notify.Patch(r.Context(), id, patch)
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	s.notifyTargetChanged(rs, t.ID)
	writeJSON(w, http.StatusOK, targetJSON(t))
}

// deleteNotifyTarget is DELETE /notifications/targets/{id}.
func (s *Server) deleteNotifyTarget(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Which target?", "", 0)
		return
	}
	if err := rs.Notify.Delete(r.Context(), id); err != nil {
		writeNotifyError(w, err)
		return
	}
	s.notifyTargetChanged(rs, id)
	w.WriteHeader(http.StatusNoContent)
}

// postNotifyTest is POST /notifications/test: send one test message to a saved target (with an
// optional edited address that is not saved), or to a kind and address before it is saved. A send
// that failed is a 200 with ok:false: the address answered, and that is the answer.
func (s *Server) postNotifyTest(w http.ResponseWriter, r *http.Request) {
	rs := s.ready.Load()
	if rs == nil {
		writeError(w, http.StatusServiceUnavailable, "starting", "Starting up…", "", 0)
		return
	}
	if rs.Notify == nil {
		internalError(w)
		return
	}
	var body struct {
		ID   string  `json:"id"`
		Kind string  `json:"kind"`
		URL  *string `json:"url"`
	}
	if !decode(w, r, &body) {
		return
	}
	ctx := r.Context()
	kind, address := body.Kind, ""
	if body.URL != nil {
		address = *body.URL
	}
	// A test of a saved target uses what is saved, unless the body edits the address for this try.
	saved := false
	if body.ID != "" {
		savedKind, savedAddress, err := rs.Notify.Address(ctx, body.ID)
		if err != nil {
			writeNotifyError(w, err)
			return
		}
		kind = savedKind
		if body.URL == nil {
			address = savedAddress
			saved = true
		}
	}
	if !saved {
		if err := notify.Check(kind, address); err != nil {
			writeNotifyError(w, err)
			return
		}
	}
	_, link, err := rs.Notify.Settings(ctx)
	if err != nil {
		internalError(w)
		return
	}
	sender := rs.NotifySender
	if sender == nil {
		sender = &notify.Sender{}
	}
	at := rs.now()
	ok, said := sender.Send(ctx, kind, address, notify.TestMessage(at, link))
	if saved {
		if err := rs.Notify.RecordTest(ctx, body.ID, ok, said); err != nil {
			internalError(w)
			return
		}
		// The saved target's last-send result moved: the notifications page refetches it (live-events-api.md v4).
		s.notifyTargetChanged(rs, body.ID)
	}
	writeJSON(w, http.StatusOK, struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}{ok, said})
}

// notifyTargetChanged sends the two frames a target's add, edit, remove or test sends: notify.changed for the
// target's row, and settings.changed notifications for the section around it (live-events-api.md v4).
func (s *Server) notifyTargetChanged(rs *Deps, id string) {
	s.changed(rs, events.KindNotifyChanged, id)
	s.changed(rs, events.KindSettingsChanged, "notifications")
}
