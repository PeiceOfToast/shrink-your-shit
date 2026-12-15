// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// The worker's half of a folder test: this machine's server wrote its marker in the folder, and the
// worker looks for it in the folder the person gave for this machine. For a read_write mapping it
// leaves a file of its own beside it, and the server checks for that one in its own view — only a
// mapping that points at the same folder has both. The server removes both when the test ends.

// pathTestWire is one folder test as a hello carries it.
type pathTestWire struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	ServerPath string `json:"serverPath"`
	Write      bool   `json:"write"`
}

// checkPathTest looks for the server's marker in the folder and, for read_write, leaves one of its
// own. It answers whether the mapping works and, when it doesn't, the sentence the person sees: the
// folder can't be opened, the marker didn't appear there, or the file of its own can't be written.
func checkPathTest(p pathTestWire) (bool, string) {
	if _, err := os.Stat(p.Path); err != nil {
		return false, "This worker can't open " + p.Path + "."
	}
	if _, err := os.Stat(filepath.Join(p.Path, ProbeName(p.ID))); err != nil {
		if os.IsNotExist(err) {
			return false, "The worker's test file didn't appear in " + p.ServerPath + ". The mapping doesn't point to the same folder."
		}
		return false, "This worker can't open " + p.Path + "."
	}
	if p.Write {
		if err := os.WriteFile(filepath.Join(p.Path, ProbeWriteName(p.ID)), []byte(ProbeContent), 0o644); err != nil {
			return false, "This worker can't write " + p.Path + "."
		}
	}
	return true, ""
}

// runPathTest checks one folder test and reports it. A report that doesn't arrive is tried again on
// the next hello: the server keeps the test waiting until it has an answer or the minute runs out.
// The worker leaves its own file for the server to find; the server removes both.
func (c *Client) runPathTest(ctx context.Context, base, token string, p pathTestWire) {
	ok, message := checkPathTest(p)
	body, err := json.Marshal(map[string]any{"id": p.ID, "ok": ok, "message": message})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/worker/v2/path-test", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	var answer struct {
		OK bool `json:"ok"`
	}
	_ = c.do(req, &answer)
}
