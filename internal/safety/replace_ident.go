// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package safety

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/PeiceOfToast/shrink-your-shit/internal/fsx"
)

// Ident is what a file is, for a replace: its file identity, size, times, link count and a sample hash. Recovery
// finds a file by these, never by its name (L-SAFE-9). It also travels the worker wire, so a paired machine and the
// server can say they saw the same file.
type Ident struct {
	FileID string `json:"fileId"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"` // unix nanoseconds
	CTime  int64  `json:"ctime"` // unix nanoseconds on Linux; 0 where the OS gives no change time here
	Links  int    `json:"links"`
	Hash   string `json:"hash"`
}

// Identify reads a file's identity: its file id, size, times and sample hash. A paired machine sends it with the
// staged file, and the server reads the file again and refuses anything that changed.
func Identify(path string) (Ident, error) { return identify(path) }

// sampleSize is the 1 MiB read from the start, the middle and the end (L-SAFE-9).
const sampleSize = 1 << 20

// identify reads a file's identity. The hash is the size plus the samples; a file read through one open handle
// is the same file the identity was taken from.
func identify(path string) (Ident, error) {
	f, err := os.Open(path)
	if err != nil {
		return Ident{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Ident{}, err
	}
	if fi.IsDir() {
		return Ident{}, fmt.Errorf("%s is a folder", path)
	}
	id, err := fsx.FileID(path)
	if err != nil {
		return Ident{}, err
	}
	links, err := fsx.LinkCount(path)
	if err != nil {
		links = 1 // not every file system counts links; the hard-link skip then does not apply
	}
	hash, err := sampleHash(f, fi.Size())
	if err != nil {
		return Ident{}, err
	}
	return Ident{
		FileID: id, Size: fi.Size(), MTime: fi.ModTime().UnixNano(), CTime: ctimeOf(fi),
		Links: links, Hash: hash,
	}, nil
}

// sampleHash is the size and up to 1 MiB each from the start, the middle and the end of the file.
func sampleHash(f *os.File, size int64) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%d:", size)
	starts := []int64{0, size/2 - sampleSize/2, size - sampleSize}
	buf := make([]byte, sampleSize)
	for _, off := range starts {
		if off < 0 {
			off = 0
		}
		n := int64(sampleSize)
		if off+n > size {
			n = size - off
		}
		if n <= 0 {
			continue
		}
		if _, err := f.ReadAt(buf[:n], off); err != nil && err != io.EOF {
			return "", err
		}
		h.Write(buf[:n])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// matches reports whether the file at path is the file id describes: the same size, mtime and sample hash. The
// file identity is not required, so a file that was moved and renamed still matches (recovery finds it by these).
func matches(path string, id Ident) bool {
	got, err := identify(path)
	if err != nil {
		return false
	}
	return got.Size == id.Size && got.MTime == id.MTime && got.Hash == id.Hash
}

// sameContent reports whether the file at path holds the same bytes as id: the same size and sample hash. The time
// is left out on purpose. A share's client keeps the timestamp it set when it wrote the file and reads the server's
// own value back once the file is renamed, so a rename moves the mtime by a few milliseconds without the file
// changing. "Is this the new file we placed?" is answered by what it holds, wherever its name says it is; "is this
// the original?" keeps the full identity, mtime included, which is what tells a look-alike at the original's name
// apart from the original.
func sameContent(path string, id Ident) bool {
	got, err := identify(path)
	if err != nil {
		return false
	}
	return got.Size == id.Size && got.Hash == id.Hash
}

// identRead is identify at the checks' call. It is a variable so a test can answer one read from a share's
// attribute cache — a value a moment stale — and let the next read answer fresh; outside tests it is identify.
var identRead = identify

// unchanged is the L-SAFE-5 check at swap time: the same file (identity), size, mtime and change time, with the
// hard-link skip. A file that changed is kept, and nothing is swapped.
func unchanged(path string, want Ident) error {
	got, err := identRead(path)
	if err != nil {
		return ErrSourceChanged
	}
	if got.FileID != want.FileID || got.Size != want.Size || got.MTime != want.MTime || got.CTime != want.CTime {
		return ErrSourceChanged
	}
	return nil
}

// Hook for tests: an identity read between two steps lets a test change the file in the window.
var afterIdentify = func(string) {}
