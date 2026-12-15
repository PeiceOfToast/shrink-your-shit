// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package workers

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Migration 13 creates the workers' settings (page 10) and the one row this program runs: the built-in
// worker "local", which takes every library and converts on this computer. Its defaults are one file at
// once and one graphics slot; a machine with no card never uses the card's place, so the default needs
// no knowledge of the hardware.
func init() {
	store.Register(store.Migration{Version: 13, Name: "workers", Up: createWorkers})
}

func createWorkers(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE workers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			address TEXT NOT NULL DEFAULT '',
			local INTEGER NOT NULL DEFAULT 0,
			slots INTEGER NOT NULL DEFAULT 1,
			gpu_slots INTEGER NOT NULL DEFAULT 1,
			hours_from TEXT,
			hours_to TEXT,
			primary_encoder TEXT
		)`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	slots, err := newWorkerSlots(tx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO workers(id, name, address, local, slots, gpu_slots)
		VALUES ('local', 'This computer', '', 1, ?, 1)`, slots)
	return err
}

// newWorkerSlots is the files-at-once a new worker starts with: page 11's processing.parallelJobs,
// clamped to the same 1 to 8. After creation the worker's own row is the authority, and a later page
// 11 change does not move it (the S3-4 brief's reading). The settings table is migration 12, present
// on every real install and absent only in a test that registers this migration alone.
func newWorkerSlots(tx *sql.Tx) (int, error) {
	var exists int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'app_settings'`).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 1, nil
	}
	var value string
	err := tx.QueryRow(`SELECT value FROM app_settings WHERE key = 'processing.parallelJobs'`).Scan(&value)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 1, nil
	case err != nil:
		return 0, err
	}
	var slots int
	if json.Unmarshal([]byte(value), &slots) != nil || slots < 1 || slots > 8 {
		return 1, nil
	}
	return slots, nil
}

// Migration 21 gives each worker its per-family encoder order and slots (the encoders API doc). Every worker that
// exists now predates them: its old primaryEncoder, gpuSlots and files at once are written as a legacy setting,
// which workers.Resolve reads with today's meaning, so the upgrade moves nobody's work until the person changes it.
// The second column is where a paired machine's own report of what it found is kept; this computer's detector is the
// local worker's report.
func init() {
	store.Register(store.Migration{Version: 21, Name: "worker-encoders", Up: addWorkerEncoders})
	store.Register(store.Migration{Version: 23, Name: "worker-hostname", Up: addWorkerHostname})
}

// addWorkerHostname is migration 23: a worker keeps the hostname its machine joined with, beside the
// name the server gives it. A paired worker from before this keeps its name, and its hostname is that name.
func addWorkerHostname(tx *sql.Tx) error {
	if _, err := tx.Exec(`ALTER TABLE workers ADD COLUMN hostname TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE workers SET hostname = name WHERE local = 0`)
	return err
}

func addWorkerEncoders(tx *sql.Tx) error {
	for _, s := range []string{
		`ALTER TABLE workers ADD COLUMN encoders TEXT`,
		`ALTER TABLE workers ADD COLUMN reported_encoders TEXT`,
	} {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`SELECT id, COALESCE(primary_encoder, ''), gpu_slots, slots FROM workers`)
	if err != nil {
		return err
	}
	type old struct {
		id, primary string
		gpu, slots  int
	}
	var olds []old
	for rows.Next() {
		var o old
		if err := rows.Scan(&o.id, &o.primary, &o.gpu, &o.slots); err != nil {
			rows.Close()
			return err
		}
		olds = append(olds, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	defaultSlots, err := newWorkerSlots(tx)
	if err != nil {
		return err
	}
	for _, o := range olds {
		// A worker still at the defaults keeps no legacy setting: it takes the new-worker defaults (every working
		// card family on with one slot, the processor 0 when a card works). Only a worker with a chosen primary
		// encoder, or a changed gpuSlots or files-at-once count, keeps the legacy mapping (worker-encoders-api.md).
		if o.primary == "" && o.gpu == 1 && o.slots == defaultSlots {
			continue
		}
		set := EncoderSetting{Legacy: &LegacyEncoders{Primary: FamilyOfEncoder(o.primary), GPUSlots: o.gpu, Slots: o.slots}}
		b, err := json.Marshal(set)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workers SET encoders = ? WHERE id = ?`, string(b), o.id); err != nil {
			return err
		}
	}
	return nil
}
