// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package pathmap

import "testing"

// A mapping applies to its folder and what is inside it, never to a folder that only shares a name prefix; the
// longest mapping wins.
func TestMappingRespectsTheBoundary(t *testing.T) {
	m := []Mapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}
	if got, ok := ToOurs("/tv/X.mkv", m); !ok || got != "/mnt/media/tv/X.mkv" {
		t.Errorf("/tv/X.mkv = %q, %v", got, ok)
	}
	if _, ok := ToOurs("/tv2/X.mkv", m); ok {
		t.Errorf("/tv2 is outside /tv but was mapped")
	}
	tv := []Mapping{{TheirPath: "/media/tv", OurPath: "/media/tv"}}
	if got, ok := ToOurs("/media/tv/X.mkv", tv); !ok || got != "/media/tv/X.mkv" {
		t.Errorf("identity map of /media/tv = %q, %v", got, ok)
	}
	if _, ok := ToOurs("/media/tv2/X.mkv", tv); ok {
		t.Errorf("/media/tv2 is outside /media/tv but was mapped")
	}
	two := []Mapping{{TheirPath: "/data", OurPath: "/mnt/data"}, {TheirPath: "/data/tv", OurPath: "/mnt/tv"}}
	if got, _ := ToOurs("/data/tv/X.mkv", two); got != "/mnt/tv/X.mkv" {
		t.Errorf("the longest mapping must win: got %q", got)
	}
}

// The same boundary and longest-match rules apply the other way round, for telling a worker its own folder.
func TestFromOursMapsBack(t *testing.T) {
	m := []Mapping{{TheirPath: "/tv", OurPath: "/mnt/media/tv"}}
	if got, ok := FromOurs("/mnt/media/tv/X.mkv", m); !ok || got != "/tv/X.mkv" {
		t.Errorf("/mnt/media/tv/X.mkv = %q, %v", got, ok)
	}
	if _, ok := FromOurs("/mnt/media/tv2/X.mkv", m); ok {
		t.Errorf("/mnt/media/tv2 is outside /mnt/media/tv but was mapped")
	}
	two := []Mapping{{TheirPath: "/data", OurPath: "/mnt/data"}, {TheirPath: "/data/tv", OurPath: "/mnt/tv"}}
	if got, _ := FromOurs("/mnt/tv/X.mkv", two); got != "/data/tv/X.mkv" {
		t.Errorf("the longest mapping must win: got %q", got)
	}
	if got, ok := FromOurs(`C:\Media\tv\X.mkv`, []Mapping{{TheirPath: "/data", OurPath: `C:\Media\`}}); !ok || got != "/data/tv/X.mkv" {
		t.Errorf("from a Windows folder with a trailing backslash = %q, %v; want /data/tv/X.mkv", got, ok)
	}
}

// Windows paths compare as the same folder however their separators are written and whatever the drive letter's case.
func TestWindowsPathsMapAcrossSeparatorsAndDriveLetters(t *testing.T) {
	win := []Mapping{{TheirPath: `D:\tv`, OurPath: "/mnt/tv"}}
	for _, p := range []string{"d:/tv/Show/x.mkv", `D:\tv\Show\x.mkv`, `d:\tv\Show\x.mkv`} {
		if got, ok := ToOurs(p, win); !ok || got != "/mnt/tv/Show/x.mkv" {
			t.Errorf("ToOurs(%q) = %q, %v; want /mnt/tv/Show/x.mkv", p, got, ok)
		}
	}
	if _, ok := ToOurs(`D:\tv2\x.mkv`, win); ok {
		t.Errorf(`D:\tv2 is outside D:\tv but was mapped`)
	}
	ours := []Mapping{{TheirPath: "/tv", OurPath: `E:\Media\TV`}}
	if got, ok := ToOurs("/tv/Show/x.mkv", ours); !ok || got != `E:\Media\TV\Show\x.mkv` {
		t.Errorf("into a Windows folder = %q, %v; want backslashes", got, ok)
	}
	if !Under(`C:\Movies\Film`, "c:/Movies") {
		t.Errorf("a drive path under a lower-case drive folder did not match")
	}
	// A mapping whose own their-side folder ends in a separator (D:\tv\ or /data/) still maps what is under it.
	for _, tc := range []struct{ their, p, want string }{
		{`D:\tv\`, `D:\tv\Show\x.mkv`, "/mnt/tv/Show/x.mkv"},
		{"/data/", "/data/tv/x.mkv", "/mnt/tv/tv/x.mkv"},
	} {
		got, ok := ToOurs(tc.p, []Mapping{{TheirPath: tc.their, OurPath: "/mnt/tv"}})
		if !ok || got != tc.want {
			t.Errorf("TheirPath %q: ToOurs(%q) = %q, %v; want %q", tc.their, tc.p, got, ok, tc.want)
		}
	}
	// A folder typed with a trailing backslash (review2 of 1831a58f): no "\/" in the result, and it is in the library.
	trailing := []Mapping{{TheirPath: "/data", OurPath: `C:\Media\`}}
	got, ok := ToOurs("/data/tv", trailing)
	if !ok || got != `C:\Media\tv` || !Under(got, `C:\Media`) {
		t.Errorf("into C:\\Media\\ = %q, %v (under C:\\Media: %v); want C:\\Media\\tv inside it", got, ok, Under(got, `C:\Media`))
	}
}

// A mapping needs an absolute folder on both sides; the page refuses the others in words.
func TestAbsolute(t *testing.T) {
	for _, p := range []string{"/", "/tv", `C:\tv`, "C:/tv", `D:\`} {
		if !Absolute(p) {
			t.Errorf("Absolute(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"", "tv", "C:", "./tv", "../tv", `\tv`} {
		if Absolute(p) {
			t.Errorf("Absolute(%q) = true, want false", p)
		}
	}
}
