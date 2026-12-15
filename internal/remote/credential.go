// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/PeiceOfToast/shrink-your-shit/internal/hw"
)

// A joined machine keeps its credential in its work folder, so it reconnects by itself after a restart instead of
// asking again. The file holds the server it joined, the worker the server made for it, that worker's token, and the
// machine id it asked with (kept from the first request, so a denied or restarted machine is recognised).

// credentialName is the file in the work folder.
const credentialName = "worker.json"

// ErrNotJoined is a worker started with no --join on a machine that has no saved credential to resume.
var ErrNotJoined = errors.New("This machine hasn't joined a server yet. Run: syp worker --join <server>")

// Credential is the saved join: where this machine belongs and how it proves it.
type Credential struct {
	Server    string `json:"server"`
	WorkerID  string `json:"workerId"`
	Name      string `json:"name"`
	Token     string `json:"token"`
	MachineID string `json:"machineId"`
	// PendingID and PendingSecret are a join request this machine sent and has not had answered: a restart polls it
	// rather than sending another.
	PendingID     string `json:"pendingId,omitempty"`
	PendingSecret string `json:"pendingSecret,omitempty"`
}

// Resumes reports whether a worker started with this credential and server address resumes as the saved worker,
// rather than asking that server to join again. Run and the installer's last line share this one rule.
func (c Credential) Resumes(address string) bool {
	base, err := baseURL(address)
	return err == nil && c.Token != "" && c.Server == base
}

func credentialPath(work string) string { return filepath.Join(work, credentialName) }

// LoadCredential reads the saved credential from the work folder; ok is false when there is none.
func LoadCredential(work string) (c Credential, ok bool, err error) {
	raw, err := os.ReadFile(credentialPath(work))
	if errors.Is(err, fs.ErrNotExist) {
		return Credential{}, false, nil
	}
	if err != nil {
		return Credential{}, false, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return Credential{}, false, fmt.Errorf("the saved credential %s is not readable (%v). Delete %s and join again with: syp worker --join <server>",
			credentialPath(work), err, credentialPath(work))
	}
	return c, true, nil
}

// SaveCredential writes the credential to the work folder with mode 0600: the token is a password.
func SaveCredential(work string, c Credential) error {
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := credentialPath(work) + ".tmp"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, credentialPath(work))
}

// newMachineID is a random id this machine keeps for its join requests.
func newMachineID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// joinEncoders are the encoder families this machine appears to have, read from what is plugged in without any test
// encode: an NVIDIA card (nvenc), an Intel render node (qsv), an AMD one (vaapi), and always the processor (cpu). The
// server's own tests say which of them really work once the machine is allowed.
func joinEncoders() []string {
	out := []string{}
	if hw.ReadNVIDIA("/dev") != "" {
		out = append(out, "nvenc")
	}
	seen := map[string]bool{}
	for _, n := range hw.ReadRenderNodes("/sys/class/drm", "/dev/dri") {
		family := map[string]string{"0x8086": "qsv", "0x1002": "vaapi"}[n.Vendor]
		if family != "" && !seen[family] {
			seen[family] = true
			out = append(out, family)
		}
	}
	return append(out, "cpu")
}
