// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package media

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The tool folder is used for ffmpeg and ffprobe only; anything else stays a PATH name, and no folder means PATH.
func TestToolDirServesFFmpegAndFFprobeOnly(t *testing.T) {
	defer SetToolDir("")
	if got := tool("ffmpeg"); got != "ffmpeg" {
		t.Fatalf("no folder: tool(ffmpeg) = %q, want the PATH name", got)
	}
	SetToolDir("/opt/syp/ffmpeg")
	if got, want := tool("ffmpeg"), filepath.Join("/opt/syp/ffmpeg", "ffmpeg"); got != want {
		t.Errorf("tool(ffmpeg) = %q, want %q", got, want)
	}
	if got, want := tool("ffprobe"), filepath.Join("/opt/syp/ffmpeg", "ffprobe"); got != want {
		t.Errorf("tool(ffprobe) = %q, want %q", got, want)
	}
	if got := tool("sh"); got != "sh" {
		t.Errorf("tool(sh) = %q, want the PATH name", got)
	}
}

// writeTools puts the named tools in dir as runnable files, as the installer's folder holds them. On Windows a tool
// is ffmpeg.exe and LookPath never finds an extensionless file, so the fake carries the suffix the real one has.
func writeTools(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// The folder a run takes the tools from: the one given, then $SYP_FFMPEG_DIR, then the install location when it holds
// both tools, then PATH. installToolDir is a seam so a test stands in for /opt/syp/ffmpeg.
func TestResolveToolDir(t *testing.T) {
	old := installToolDir
	t.Cleanup(func() { installToolDir = old })
	defer SetToolDir("")
	install := t.TempDir()
	installToolDir = install
	t.Setenv("SYP_FFMPEG_DIR", "")
	// An empty environment: nothing is found on PATH, as on a worker started by a unit with no PATH of its own.
	t.Setenv("PATH", "")

	if got := ResolveToolDir(""); got != "" {
		t.Fatalf("no folder, no env, an install location without the tools = %q; want PATH", got)
	}
	writeTools(t, install, "ffmpeg")
	if got := ResolveToolDir(""); got != "" {
		t.Fatalf("an install location with ffmpeg only = %q; want PATH", got)
	}
	writeTools(t, install, "ffprobe")
	if got := ResolveToolDir(""); got != install {
		t.Fatalf("an install location with both tools = %q; want %q", got, install)
	}
	// The folder it answers with is the folder the runs then find both tools in.
	SetToolDir(ResolveToolDir(""))
	if got := MissingTool(); got != "" {
		t.Fatalf("the tools the install location answers with: %q missing; want both found", got)
	}
	SetToolDir("")
	env := t.TempDir()
	t.Setenv("SYP_FFMPEG_DIR", env)
	if got := ResolveToolDir(""); got != env {
		t.Fatalf("$SYP_FFMPEG_DIR = %q; want %q", got, env)
	}
	given := t.TempDir()
	if got := ResolveToolDir(given); got != given {
		t.Fatalf("the folder given = %q; want %q", got, given)
	}
}

// MissingTool names the first of ffmpeg and ffprobe the tool folder does not hold, and says nothing when both are
// there.
func TestMissingTool(t *testing.T) {
	defer SetToolDir("")
	dir := t.TempDir()
	SetToolDir(dir)
	if got := MissingTool(); got != "ffmpeg" {
		t.Fatalf("an empty tool folder = %q; want ffmpeg", got)
	}
	writeTools(t, dir, "ffmpeg")
	if got := MissingTool(); got != "ffprobe" {
		t.Fatalf("a tool folder with ffmpeg only = %q; want ffprobe", got)
	}
	writeTools(t, dir, "ffprobe")
	if got := MissingTool(); got != "" {
		t.Fatalf("a tool folder with both = %q; want none missing", got)
	}
}
