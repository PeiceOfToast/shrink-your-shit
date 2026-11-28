// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package api

import (
	"testing"
	"time"

	"github.com/PeiceOfToast/shrink-your-shit/internal/store"
)

// Two backups made in the same minute have different names, and a copy the app made says why it exists.
func TestBackupNamesHaveSecondsAndAReason(t *testing.T) {
	at := time.Date(2026, 11, 28, 20, 54, 12, 0, time.UTC)
	same := time.Date(2026, 11, 28, 20, 54, 47, 0, time.UTC)
	manual := backupItemOf(store.Backup{ID: "1", Reason: "manual", CreatedAt: at})
	other := backupItemOf(store.Backup{ID: "2", Reason: "manual", CreatedAt: same})
	if manual.Name == other.Name {
		t.Errorf("two backups in one minute share the name %q", manual.Name)
	}
	if want := "Backup from 28 Nov 2026 20:54:12 UTC"; manual.Name != want {
		t.Errorf("manual name = %q, want %q", manual.Name, want)
	}
	restore := backupItemOf(store.Backup{ID: "3", Reason: "before_restore", CreatedAt: at})
	if want := "Before a restore from 28 Nov 2026 20:54:12 UTC"; restore.Name != want {
		t.Errorf("app copy name = %q, want %q", restore.Name, want)
	}
}
