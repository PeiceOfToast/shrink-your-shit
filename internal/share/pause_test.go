// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package share

import (
	"context"
	"database/sql"
	"testing"
)

// TestDeleteShareClearsItsPause: a library that waited for a share must not stay waiting after the
// share's row is gone — nothing would ever clear the pause again. The service refuses to delete a
// share a library uses, so this is the store-level guard for a removal that raced an add (S3-7 §4).
func TestDeleteShareClearsItsPause(t *testing.T) {
	st, db := openStore(t)
	ctx := context.Background()
	addr, err := ParseAddress("//nas/media", "")
	if err != nil {
		t.Fatal(err)
	}
	sh, _, err := st.Save(ctx, NewShare{Name: "media", Address: addr, Password: []byte("hunter2-hunter2")})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO libraries (name, path, share_id, watch, share_paused, share_down_at)
			VALUES ('Films', '/var/lib/syp/shares/1', ?, 'daily', 1, 1800000000000)`, sh.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if err := st.Delete(ctx, sh.ID); err != nil {
		t.Fatal(err)
	}
	var paused int
	var at sql.NullInt64
	if err := db.Read().QueryRowContext(ctx,
		`SELECT share_paused, share_down_at FROM libraries WHERE name = 'Films'`).Scan(&paused, &at); err != nil {
		t.Fatal(err)
	}
	if paused != 0 || at.Valid {
		t.Fatalf("library = paused %d, down at %v; the pause must go with the share", paused, at)
	}
}
