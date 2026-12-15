// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package pathmap

import "strings"

// Mapping says that a folder on the other machine is the same folder as one here. Both sides are absolute.
type Mapping struct {
	TheirPath string `json:"theirPath"`
	OurPath   string `json:"ourPath"`
}

// ToOurs maps a folder on the other machine to ours by the longest mapping whose folder it sits under.
func ToOurs(p string, mappings []Mapping) (string, bool) {
	return translate(p, mappings, func(m Mapping) string { return m.TheirPath }, func(m Mapping) string { return m.OurPath })
}

// FromOurs maps one of our folders to the other machine the same way, so a worker is told its own path for a share.
func FromOurs(p string, mappings []Mapping) (string, bool) {
	return translate(p, mappings, func(m Mapping) string { return m.OurPath }, func(m Mapping) string { return m.TheirPath })
}

// translate finds the mapping whose from-folder holds p and puts p under that mapping's to-folder.
func translate(p string, mappings []Mapping, from, to func(Mapping) string) (string, bool) {
	best := -1
	var out string
	np := norm(p)
	for _, m := range mappings {
		f := from(m)
		if !Under(p, f) {
			continue
		}
		pre := norm(f)
		if len(pre) > best {
			best = len(pre)
			// A folder typed with a trailing separator (C:\Media\) joins without doubling it.
			out = strings.TrimRight(to(m), `/\`) + withSeparators(to(m), restOf(np, pre))
		}
	}
	return out, best >= 0
}

// Under says whether p is the folder prefix or sits inside it. A folder that only shares a name prefix is not inside.
// Windows paths compare as the same folder however their separators are written, and a drive letter ignores case.
func Under(p, prefix string) bool {
	np, pre := norm(p), norm(prefix)
	if pre == "" || pre == "/" {
		return strings.HasPrefix(np, "/") || isDrive(np)
	}
	return np == pre || strings.HasPrefix(np, pre+"/")
}

// Absolute is a rooted path, or a Windows drive path.
func Absolute(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

// norm makes a path comparable: a backslash is a slash, a drive letter is lower case, and a trailing slash goes.
func norm(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if isDrive(p) {
		p = strings.ToLower(p[:1]) + p[1:]
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

// isDrive says whether p starts with a Windows drive letter ("C:").
func isDrive(p string) bool {
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

// restOf is the part of np that follows its folder pre, with a leading slash.
func restOf(np, pre string) string {
	rest := np[len(pre):]
	if pre == "/" {
		rest = np[1:]
	}
	if rest != "" && !strings.HasPrefix(rest, "/") {
		rest = "/" + rest
	}
	return rest
}

// withSeparators gives rest the separators its base folder uses: a Windows folder gets backslashes.
func withSeparators(base, rest string) string {
	if strings.Contains(base, "\\") && !strings.Contains(base, "/") {
		return strings.ReplaceAll(rest, "/", "\\")
	}
	return rest
}
