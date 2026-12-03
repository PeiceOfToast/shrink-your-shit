// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package workers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// The person's per-family setting is stored and read back, and the worker's report is kept beside it.
func TestEncoderSettingIsStored(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	w, err := s.Get(ctx, LocalID)
	if err != nil {
		t.Fatal(err)
	}
	w.Encoders = EncoderSetting{Custom: []Encoder{{Family: "qsv", Slots: 2}, {Family: "cpu", Slots: 1}}}
	if err := s.Save(ctx, w); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, LocalID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.Encoders.Custom) != fmt.Sprint([]Encoder{{Family: "qsv", Slots: 2}, {Family: "cpu", Slots: 1}}) {
		t.Errorf("setting = %+v; want the qsv 2, cpu 1 list", got.Encoders)
	}

	// The report is the worker's own word, written on its own; it does not move the person's setting.
	if err := s.SetReport(ctx, LocalID, []hw.FamilyReport{report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK)}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Get(ctx, LocalID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Report) != 2 || got.Report[0].Family != "qsv" || got.Report[0].Status != hw.FamilyOK {
		t.Errorf("report = %+v; want qsv ok and cpu", got.Report)
	}
	if len(got.Encoders.Custom) != 2 || got.Encoders.Custom[0] != (Encoder{Family: "qsv", Slots: 2}) {
		t.Errorf("setting after a report = %+v; want qsv 2, cpu 1", got.Encoders)
	}
	if err := s.SetReport(ctx, "nope", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("report for an unknown worker = %v; want ErrNotFound", err)
	}
}

// A fresh install's built-in worker is still at the defaults, so it takes the new-worker defaults and no legacy
// setting: every working card family on with one slot, and the processor off while a card works. With NVENC and QSV
// both working, each is at 1 and the processor at 0 (the dev-qa finding on #1025).
func TestFreshInstallTakesTheNewWorkerDefaults(t *testing.T) {
	w, err := openStore(t).Get(context.Background(), LocalID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Encoders.Legacy != nil || w.Encoders.Custom != nil {
		t.Fatalf("setting = %+v; want no stored setting, so the new-worker defaults apply", w.Encoders)
	}
	both := Resolve(w.Encoders, []hw.FamilyReport{report("nvenc", hw.FamilyOK), report("qsv", hw.FamilyOK)}, 1)
	sameShape(t, both, "nvenc:1:ok", "qsv:1:ok", "cpu:0:ok")
	card := Resolve(w.Encoders, []hw.FamilyReport{report("qsv", hw.FamilyOK)}, 1)
	sameShape(t, card, "qsv:1:ok", "cpu:0:ok")
	noCard := Resolve(w.Encoders, nil, 1)
	sameShape(t, noCard, "cpu:1:ok")
}

// Migration 21 writes no legacy setting for a row still at the defaults (no primary encoder, one gpu slot, the
// default files at once), and writes one for a row whose gpuSlots changed.
func TestMigrationLeavesADefaultWorkerWithoutALegacySetting(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE workers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			hostname TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL DEFAULT '',
			local INTEGER NOT NULL DEFAULT 0,
			slots INTEGER NOT NULL DEFAULT 1,
			gpu_slots INTEGER NOT NULL DEFAULT 1,
			hours_from TEXT,
			hours_to TEXT,
			primary_encoder TEXT
		)`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO workers(id, name, address, local, slots, gpu_slots, primary_encoder)
			VALUES ('local', 'This computer', '', 1, 1, 1, NULL),
			       ('moved', 'Moved', '', 0, 1, 2, NULL)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, addWorkerEncoders); err != nil {
		t.Fatal(err)
	}
	var local, moved sql.NullString
	if err := db.Read().QueryRow(`SELECT encoders FROM workers WHERE id = 'local'`).Scan(&local); err != nil {
		t.Fatal(err)
	}
	if local.Valid {
		t.Errorf("default worker's encoders = %q; want none, so the new-worker defaults apply", local.String)
	}
	if err := db.Read().QueryRow(`SELECT encoders FROM workers WHERE id = 'moved'`).Scan(&moved); err != nil {
		t.Fatal(err)
	}
	if !moved.Valid || !strings.Contains(moved.String, `"legacy"`) {
		t.Errorf("changed worker's encoders = %q; want a legacy setting", moved.String)
	}
}

// Migration 21 on a database from before it: both columns arrive, and each worker's old primaryEncoder, gpuSlots and
// files at once become the legacy setting that keeps its behaviour.
func TestMigrationAddsEncoderSettingsToExistingWorkers(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE workers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			hostname TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL DEFAULT '',
			local INTEGER NOT NULL DEFAULT 0,
			slots INTEGER NOT NULL DEFAULT 1,
			gpu_slots INTEGER NOT NULL DEFAULT 1,
			hours_from TEXT,
			hours_to TEXT,
			primary_encoder TEXT
		)`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO workers(id, name, address, local, slots, gpu_slots, primary_encoder)
			VALUES ('local', 'This computer', '', 1, 3, 1, 'h264_qsv'),
			       ('studio', 'Studio', '10.0.0.5', 0, 4, 0, NULL)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, addWorkerEncoders); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]LegacyEncoders{
		"local":  {Primary: "qsv", GPUSlots: 1, Slots: 3},
		"studio": {Primary: "", GPUSlots: 0, Slots: 4},
	} {
		var enc, rep sql.NullString
		if err := db.Read().QueryRow(`SELECT encoders, reported_encoders FROM workers WHERE id = ?`, id).Scan(&enc, &rep); err != nil {
			t.Fatal(err)
		}
		if rep.Valid {
			t.Errorf("%s report = %q; want none before a worker has said anything", id, rep.String)
		}
		var set EncoderSetting
		if err := json.Unmarshal([]byte(enc.String), &set); err != nil {
			t.Fatalf("%s setting = %q: %v", id, enc.String, err)
		}
		if set.Legacy == nil || *set.Legacy != want {
			t.Errorf("%s setting = %+v; want legacy %+v", id, set, want)
		}
	}

	// The local worker keeps its behaviour: h264_qsv's family first, the graphics slot on it, the rest on the
	// processor, and a machine without a card uses all four files at once on the processor.
	local := Resolve(EncoderSetting{Legacy: &LegacyEncoders{Primary: "qsv", GPUSlots: 1, Slots: 3}},
		[]hw.FamilyReport{report("qsv", hw.FamilyOK), report("cpu", hw.FamilyOK)}, 3)
	sameShape(t, local, "qsv:1:ok", "cpu:2:ok")
	remote := Resolve(EncoderSetting{Legacy: &LegacyEncoders{Slots: 4}}, nil, 4)
	sameShape(t, remote, "cpu:4:ok")
}

// migrateRow runs migration 21 over one worker row inserted by insert, and returns that row's stored setting.
func migrateRow(t *testing.T, insert string) sql.NullString {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE workers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			hostname TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL DEFAULT '',
			local INTEGER NOT NULL DEFAULT 0,
			slots INTEGER NOT NULL DEFAULT 1,
			gpu_slots INTEGER NOT NULL DEFAULT 1,
			hours_from TEXT,
			hours_to TEXT,
			primary_encoder TEXT
		)`); err != nil {
			return err
		}
		_, err := tx.Exec(insert)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, addWorkerEncoders); err != nil {
		t.Fatal(err)
	}
	var enc sql.NullString
	if err := db.Read().QueryRow(`SELECT encoders FROM workers WHERE id = 'w'`).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	return enc
}

// The skip rule's files-at-once clause: a row whose files at once changed, with no primary and one gpu slot, keeps its
// legacy setting, so its count is what the person set (the default is 1 when app_settings is absent).
func TestMigrationKeepsLegacyWhenOnlyFilesAtOnceChanged(t *testing.T) {
	enc := migrateRow(t, `INSERT INTO workers(id, name, address, local, slots, gpu_slots, primary_encoder)
		VALUES ('w', 'Changed', '', 0, 3, 1, NULL)`)
	var set EncoderSetting
	if !enc.Valid || json.Unmarshal([]byte(enc.String), &set) != nil || set.Legacy == nil {
		t.Fatalf("encoders = %q; want a legacy setting, since files at once is not the default", enc.String)
	}
	if set.Legacy.Slots != 3 || set.Legacy.GPUSlots != 1 || set.Legacy.Primary != "" {
		t.Errorf("legacy = %+v; want slots 3, gpu 1, no primary", set.Legacy)
	}
}

// The skip rule's primary clause: a chosen primary encoder keeps its legacy setting even with the gpu and files-at-once
// counts at their defaults, so the family it named still goes first.
func TestMigrationKeepsLegacyPrimaryWithDefaultCounts(t *testing.T) {
	enc := migrateRow(t, `INSERT INTO workers(id, name, address, local, slots, gpu_slots, primary_encoder)
		VALUES ('w', 'Primary', '', 0, 1, 1, 'h264_qsv')`)
	var set EncoderSetting
	if !enc.Valid || json.Unmarshal([]byte(enc.String), &set) != nil || set.Legacy == nil {
		t.Fatalf("encoders = %q; want a legacy setting, since a primary encoder was chosen", enc.String)
	}
	if set.Legacy.Primary != "qsv" || set.Legacy.GPUSlots != 1 || set.Legacy.Slots != 1 {
		t.Errorf("legacy = %+v; want primary qsv with the default counts", set.Legacy)
	}
}
