// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

//go:build unix

package fsx

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// fileStat is a file's stat with the two parts the catalog needs: the identity that survives a
// rename and how many names point at it.
func fileStat(path string) (*syscall.Stat_t, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("read %s: the system does not describe a Unix file", path)
	}
	return st, nil
}

// FileID identifies the file by its device and inode, so a renamed file keeps its id.
func FileID(path string) (string, error) {
	st, err := fileStat(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", uint64(st.Dev), uint64(st.Ino)), nil
}

// FileKey is the part of a file id that a new mount does not change: the inode. A network mount
// (NFS, SMB, FUSE) gets a new anonymous device number every time it is mounted, so the device in
// FileID cannot be compared across one. An id this package did not write has no key.
func FileKey(id string) string {
	_, ino, ok := strings.Cut(id, ":")
	if !ok || ino == "" {
		return ""
	}
	return ino
}

// SameFileID says whether two ids still name the same file after the library was mounted again:
// the same inode, whatever device number each was recorded under. A file that was replaced has a
// different inode and is not the same file. The caller compares size and mtime as it did before.
func SameFileID(a, b string) bool {
	key := FileKey(a)
	return key != "" && key == FileKey(b)
}

// LinkCount is how many names point at the file; more than one means a hard link we leave alone.
func LinkCount(path string) (int, error) {
	st, err := fileStat(path)
	if err != nil {
		return 0, err
	}
	return int(st.Nlink), nil
}

// Owner is the file's owner and group ids; ok is false where the system has none to give.
func Owner(path string) (uid, gid int, ok bool) {
	st, err := fileStat(path)
	if err != nil {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}
