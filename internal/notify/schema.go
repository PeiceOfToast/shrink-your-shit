// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

// Package notify is the Notifications settings (page 11): the targets a person makes (a webhook or a
// Discord webhook), the events each target gets, the address kept sealed under secret.key the same way
// a share's password is, and the sender that posts to them. The summary's mode and time, and the
// app's own address for links, are settings of this package too.
package notify

import (
	"database/sql"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Migration 17 is the notification targets: one row per target, its address sealed, and what the last
// send did. Migrations 16 and below shipped; this one is the first after them.
func init() {
	store.Register(store.Migration{Version: 17, Name: "notify-targets", Up: createTargets})
	store.Register(store.Migration{Version: 18, Name: "integrations", Up: createIntegrations})
}

// createIntegrations is the connections to media apps (page 11, Connections): one row per instance, its key sealed
// under secret.key the same way a target's address is, its path mappings as JSON, and what its last test or tell found.
func createIntegrations(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE integrations (
		id             TEXT PRIMARY KEY,
		kind           TEXT    NOT NULL CHECK (kind IN ('sonarr', 'radarr', 'plex', 'jellyfin')),
		name           TEXT    NOT NULL,
		url            TEXT    NOT NULL,
		key_sealed     BLOB    NOT NULL,
		mappings       TEXT    NOT NULL DEFAULT '[]',
		enabled        INTEGER NOT NULL DEFAULT 1,
		last_ok        INTEGER,
		last_message   TEXT    NOT NULL DEFAULT '',
		last_at        INTEGER,
		failing_since  INTEGER,
		created        INTEGER NOT NULL
	)`)
	return err
}

func createTargets(tx *sql.Tx) error {
	// The address is sealed under secret.key, so a copy of the database holds no working webhook.
	// fails and first_fail_at are the streak a send is failing on: the page shows failingSince once
	// three in a row have failed, dated from the first of them.
	if _, err := tx.Exec(`CREATE TABLE notify_targets (
		id             TEXT PRIMARY KEY,
		name           TEXT    NOT NULL,
		kind           TEXT    NOT NULL CHECK (kind IN ('webhook', 'discord')),
		url_sealed     BLOB    NOT NULL,
		enabled        INTEGER NOT NULL DEFAULT 1,
		events         TEXT    NOT NULL DEFAULT '[]',
		last_ok        INTEGER,
		last_message   TEXT    NOT NULL DEFAULT '',
		last_at        INTEGER,
		fails          INTEGER NOT NULL DEFAULT 0,
		first_fail_at  INTEGER,
		failing_since  INTEGER,
		created        INTEGER NOT NULL
	)`); err != nil {
		return err
	}
	return nil
}
