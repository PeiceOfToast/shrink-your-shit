// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// ErrUsage is a `syp worker` line that is not a join or a resume.
var ErrUsage = errors.New("usage: syp worker [--join <address>] [--work <folder>]")

// InLAN says whether an address may use plain HTTP: this machine, or a private or link-local address
// (10/8, 172.16/12, 192.168/16, 169.254/16, fc00::/7, fe80::/10). Anything else needs TLS (L-REM-2).
func InLAN(host string) bool {
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// InstallerURL is the published installer. The server one-liner and the worker one-liner both run it. A build from
// the rebuild branch points at the rolling rebuild pre-release; a release build (the release workflow, on a vX.Y.Z
// tag) sets it with -ldflags "-X .../internal/remote.InstallerURL=..." to its own release, so a server hands out the
// installer of the version it runs.
var InstallerURL = "https://github.com/PeiceOfToast/shrink-your-shit/releases/download/rebuild/install.sh"

// JoinCommand is the line the Workers page shows for the other machine: the published installer, run as a worker that
// asks to join address. It is empty when address is not a plain host:port. It runs as root, as the server one-liner does (README); a user who is not root adds sudo.
func JoinCommand(address string) string {
	if !plainJoinAddress(address) {
		return ""
	}
	return installCommand() + " sh --worker " + address
}

// installCommand is the one-liner that runs the installer with wget or curl, whichever the machine has. It keeps the
// script in a variable first, so a failed download stops the line before sh runs. The server one-liner in README.md
// is this text alone; the worker one-liner adds --worker. Keep them in step with deploy/install.sh's header.
func installCommand() string {
	return `if command -v wget >/dev/null 2>&1; then get_syp() { wget -nv -O- "$1"; }; elif command -v curl >/dev/null 2>&1; then get_syp() { curl -fsSL "$1"; }; else echo "install: needs wget or curl; install one with: apt install wget" >&2; false; fi && s=$(get_syp ` + InstallerURL + `) && { [ -n "$s" ] || { echo "install: the download was empty; try again" >&2; false; }; } && sh -c "$s"`
}

// plainJoinAddress is the one rule for an address in that line: a host that starts with a letter or digit, then letters,
// digits, dot, dash and underscore; a colon; and a port of digits only. install.sh applies the same rule to --worker, so
// the two cannot disagree. Anything else would put text into a line a person runs as root.
func plainJoinAddress(address string) bool {
	host, port, ok := strings.Cut(address, ":")
	if !ok || host == "" || port == "" {
		return false
	}
	for i, r := range host {
		alnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if i == 0 && !alnum || i > 0 && !alnum && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ParseJoinArgs reads the words after `syp worker`: the flag --join <address>, optionally --work <folder>, where a job
// in a library this machine does not see keeps its files while it runs. With no --join the address is empty: the
// machine resumes from its saved credential. A word that is not a flag is refused, so a code from the old command is
// not silently ignored.
func ParseJoinArgs(args []string) (address, work string, err error) {
	fs := flag.NewFlagSet("syp worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	join := fs.String("join", "", "the server's address, e.g. 192.168.1.10:8484")
	workDir := fs.String("work", "", "where a job from a library this machine does not see waits while it runs")
	if err := fs.Parse(args); err != nil {
		return "", "", ErrUsage
	}
	if len(fs.Args()) != 0 {
		return "", "", ErrUsage
	}
	return strings.TrimSpace(*join), *workDir, nil
}

// JoinAddress is the address a pairing command carries: the port this server listens on, on a private
// address the other machine can reach. The browser's own host is not it — a person signing in on this
// computer would hand out 127.0.0.1.
func JoinAddress(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host != "" && host != "0.0.0.0" && host != "::" {
		return net.JoinHostPort(host, port)
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ip, _, err := net.ParseCIDR(a.String())
				if err != nil || ip.IsLoopback() || ip.To4() == nil {
					continue
				}
				if lan := netip.MustParseAddr(ip.String()); lan.IsPrivate() {
					return net.JoinHostPort(lan.String(), port)
				}
			}
		}
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// CheckJoinAddress says whether address is one a worker can join: a host:port, or an http or https URL.
func CheckJoinAddress(address string) error {
	_, err := baseURL(address)
	return err
}

// baseURL turns an address a person typed into the URL the wire calls: a bare host:port is plain
// HTTP, and a URL keeps its scheme.
func baseURL(address string) (string, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "", errors.New("the server's address is not a host:port")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("the server's address must start with http:// or https://")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}
