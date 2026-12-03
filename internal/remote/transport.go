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

// ErrUsage is a `syp worker` line that is not a join.
var ErrUsage = errors.New("usage: syp worker --join <address> [--work <folder>] <code>")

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

// JoinCommand is the line page 10 shows for the other machine, exactly what `syp worker` takes.
func JoinCommand(address, code string) string {
	return "syp worker --join " + address + " " + code
}

// ParseJoinArgs reads the words after `syp worker`: the flags --join <address> and optionally --work <folder>, where
// a job in a library this machine does not see keeps its files while it runs, then the code. It is the one parser
// the client and the test that the page's command works share.
func ParseJoinArgs(args []string) (address, code, work string, err error) {
	fs := flag.NewFlagSet("syp worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	join := fs.String("join", "", "the server's address, e.g. 192.168.1.10:8484")
	workDir := fs.String("work", "", "where a job from a library this machine does not see waits while it runs")
	if err := fs.Parse(args); err != nil {
		return "", "", "", ErrUsage
	}
	rest := fs.Args()
	if *join == "" || len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return "", "", "", ErrUsage
	}
	return *join, rest[0], *workDir, nil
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
