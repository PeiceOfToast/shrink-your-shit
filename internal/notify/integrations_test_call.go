// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package notify

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// probeTimeout is how long an app has to answer a test or a tell. A variable so a test can shorten it.
var probeTimeout = 60 * time.Second

// TestRequest is a Test: by id (the saved settings, with any field given used for this test only), or a new instance
// by kind and URL with its key.
type TestRequest struct {
	ID           string
	Kind         string
	URL          string
	APIKey       string
	PathMappings *[]PathMapping
}

// TestFolder is one folder the app has, and where it is on our side: OurPath nil when no mapping applies.
type TestFolder struct {
	TheirPath string
	OurPath   *string
	InLibrary bool
}

// TestResult is what a Test says. A failed test is OK false with the sentence; it is not an error.
type TestResult struct {
	OK      bool
	Message string
	Version *string
	Folders []TestFolder
}

// TestIntegration reads the app: its version, then its folders, mapped to ours. libraryPaths are the libraries' folders,
// for InLibrary. The saved lastResult is not changed by a test.
func (s *Store) TestIntegration(ctx context.Context, req TestRequest, libraryPaths []string) (TestResult, error) {
	kind, base, key := req.Kind, req.URL, req.APIKey
	var mappings []PathMapping
	if req.ID != "" {
		saved, err := s.integrationRowOf(ctx, req.ID)
		if err != nil {
			return TestResult{}, err
		}
		kind, base = saved.Kind, saved.URL
		mappings = saved.PathMappings
		if key == "" {
			k, err := s.integrationKey(saved.apiKey)
			if err != nil {
				return TestResult{}, fmt.Errorf("open the saved key: %w", err)
			}
			key = k
		}
	}
	if req.URL != "" {
		base = req.URL
	}
	if req.PathMappings != nil {
		mappings = *req.PathMappings
	}
	if err := checkKind(kind); err != nil {
		return TestResult{}, err
	}
	if err := checkURL(base); err != nil {
		return TestResult{}, err
	}
	if strings.TrimSpace(key) == "" {
		return TestResult{}, InvalidIntegration{Code: "missing_key", Field: "apiKey", Message: "Enter the app's key."}
	}
	if err := checkMappings(mappings); err != nil {
		return TestResult{}, err
	}
	version, theirs, msg, ok := probe(ctx, kind, strings.TrimRight(strings.TrimSpace(base), "/"), key)
	if !ok {
		return TestResult{OK: false, Message: msg, Folders: []TestFolder{}}, nil
	}
	folders := make([]TestFolder, 0, len(theirs))
	for _, p := range theirs {
		f := TestFolder{TheirPath: p}
		if ours, found := toOurs(p, mappings); found {
			f.OurPath = &ours
			for _, lib := range libraryPaths {
				if under(ours, lib) {
					f.InLibrary = true
					break
				}
			}
		}
		folders = append(folders, f)
	}
	return TestResult{OK: true, Message: "Connected to " + KindLabel(kind) + " " + version + ".", Version: &version, Folders: folders}, nil
}

// probe asks the app for its version and folders. ok false carries the sentence the page shows.
func probe(ctx context.Context, kind, base, key string) (version string, folders []string, msg string, ok bool) {
	label := KindLabel(kind)
	switch kind {
	case KindSonarr, KindRadarr:
		body, st, err := call(ctx, base, "/api/v3/system/status", map[string]string{"X-Api-Key": key})
		if msg, bad := failure(label, "API key", st, err, base); bad {
			return "", nil, msg, false
		}
		var status struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(body, &status); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		rb, st, err := call(ctx, base, "/api/v3/rootfolder", map[string]string{"X-Api-Key": key})
		if msg, bad := failure(label, "API key", st, err, base); bad {
			return "", nil, msg, false
		}
		var roots []struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(rb, &roots); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		for _, r := range roots {
			folders = append(folders, r.Path)
		}
		return status.Version, folders, "", true
	case KindPlex:
		body, st, err := call(ctx, base, "/identity", map[string]string{"X-Plex-Token": key})
		if msg, bad := failure(label, "token", st, err, base); bad {
			return "", nil, msg, false
		}
		var id struct {
			Version string `xml:"version,attr"`
		}
		if err := xml.Unmarshal(body, &id); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		sb, st, err := call(ctx, base, "/library/sections", map[string]string{"X-Plex-Token": key})
		if msg, bad := failure(label, "token", st, err, base); bad {
			return "", nil, msg, false
		}
		var sections struct {
			Directories []struct {
				Locations []struct {
					Path string `xml:"path,attr"`
				} `xml:"Location"`
			} `xml:"Directory"`
		}
		if err := xml.Unmarshal(sb, &sections); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		for _, d := range sections.Directories {
			for _, l := range d.Locations {
				folders = append(folders, l.Path)
			}
		}
		return plexVersion(id.Version), folders, "", true
	case KindJellyfin:
		hdr := map[string]string{"Authorization": `MediaBrowser Token="` + key + `"`}
		body, st, err := call(ctx, base, "/System/Info", hdr)
		if msg, bad := failure(label, "API key", st, err, base); bad {
			return "", nil, msg, false
		}
		var info struct {
			Version string `json:"Version"`
		}
		if err := json.Unmarshal(body, &info); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		vb, st, err := call(ctx, base, "/Library/VirtualFolders", hdr)
		if msg, bad := failure(label, "API key", st, err, base); bad {
			return "", nil, msg, false
		}
		var vfs []struct {
			Locations []string `json:"Locations"`
		}
		if err := json.Unmarshal(vb, &vfs); err != nil {
			return "", nil, label + " answered, but not in the form the app uses.", false
		}
		for _, v := range vfs {
			folders = append(folders, v.Locations...)
		}
		return info.Version, folders, "", true
	}
	return "", nil, "Pick Sonarr, Radarr, Plex or Jellyfin.", false
}

// plexVersion keeps the first three dotted parts: "1.41.3.9314-a0bfb8370" is "1.41.3".
func plexVersion(v string) string {
	parts := strings.SplitN(v, ".", 4)
	if len(parts) > 3 {
		parts = parts[:3]
	}
	return strings.Join(parts, ".")
}

// call makes one GET. Redirects are not followed, so the key never goes to the address a redirect names.
func call(ctx context.Context, base, path string, headers map[string]string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return body, resp.StatusCode, err
}

// failure is the sentence for a call that did not give an answer the test can use; bad false means it did.
func failure(label, keyword string, status int, err error, base string) (string, bool) {
	if err != nil {
		u, _ := url.Parse(base)
		host := ""
		if u != nil {
			host = u.Host
		}
		var cert *tls.CertificateVerificationError
		var ne net.Error
		switch {
		case errors.As(err, &cert):
			return "Could not make a secure connection to " + host + " (certificate check failed).", true
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			return label + " didn't answer in 60 s.", true
		}
		return "Could not reach " + host + ".", true
	}
	switch {
	case status >= 200 && status < 300:
		return "", false
	case status == http.StatusUnauthorized:
		return label + " answered 401: the " + keyword + " is wrong.", true
	case status >= 300 && status < 400:
		return label + " answered with a redirect to another address; check the address.", true
	}
	return label + " answered " + fmt.Sprint(status) + ".", true
}

// toOurs maps a folder on the app's side to ours by the longest mapping whose folder it sits under.
func toOurs(p string, mappings []PathMapping) (string, bool) {
	best := -1
	var out string
	np := norm(p)
	for _, m := range mappings {
		if !under(p, m.TheirPath) {
			continue
		}
		pre := norm(m.TheirPath)
		if len(pre) > best {
			best = len(pre)
			// A folder typed with a trailing separator (C:\Media\) joins without doubling it.
			out = strings.TrimRight(m.OurPath, `/\`) + withSeparators(m.OurPath, restOf(np, pre))
		}
	}
	return out, best >= 0
}

// under says whether p is the folder prefix or sits inside it. A folder that only shares a name prefix is not inside.
// Windows paths compare as the same folder however their separators are written, and a drive letter ignores case.
func under(p, prefix string) bool {
	np, pre := norm(p), norm(prefix)
	if pre == "" || pre == "/" {
		return strings.HasPrefix(np, "/") || isDrive(np)
	}
	return np == pre || strings.HasPrefix(np, pre+"/")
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
