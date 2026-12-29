package main

import (
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Serve terminates HTTPS on the default port and preserves the incoming
// Host for HTTP backends. Forwarded headers never select the trusted origin.
var serveOrigin = regexp.MustCompile(`^https://([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.){2}ts\.net$`)

func validOrigin(origin string) bool { return serveOrigin.MatchString(origin) }

func allowedRequest(r *http.Request, origin string) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	values := r.Header.Values("Origin")
	if origin == "" {
		host := (&url.URL{Host: r.Host}).Hostname()
		if host != "127.0.0.1" && host != "localhost" {
			return false
		}
		return len(values) == 0 || len(values) == 1 && (values[0] == "" || values[0] == "http://"+r.Host)
	}
	if r.Host != strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://") {
		return false
	}
	if len(values) == 0 {
		return r.Method == "GET" || r.Method == "HEAD"
	}
	return len(values) == 1 && values[0] == origin
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func directAddress(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && (host == "127.0.0.1" || ip.IsPrivate() || tailnet.Contains(ip))
}

// Accept only literal local, LAN and Tailscale addresses on the published
// port. Never use DNS names or forwarded headers to choose an ICE address.
func (s *server) directIP(authority string) string {
	host, ok := strings.CutSuffix(authority, ":"+s.httpPort)
	if !ok {
		return ""
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	if !directAddress(host) || (s.bindIP != "0.0.0.0" && s.bindIP != host) {
		return ""
	}
	return host
}

func (s *server) validEndpoints() bool {
	if s.bindIP != "" {
		return s.lanIP == "" && s.tailIP == "" && s.origin == "" &&
			(s.bindIP == "0.0.0.0" || directAddress(s.bindIP))
	}
	if s.origin != "" && !validOrigin(s.origin) &&
		(s.tailIP == "" || s.origin != "http://"+s.tailIP+":"+s.httpPort) {
		return false
	}
	if s.lanIP != "" {
		ip, err := netip.ParseAddr(s.lanIP)
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return false
		}
	}
	if s.tailIP == "" {
		return s.lanIP == "" || s.origin == ""
	}
	ip, err := netip.ParseAddr(s.tailIP)
	return s.origin != "" && err == nil && tailnet.Contains(ip)
}

// Only called after validating Host against the request origin.
// The public session ID never contains the internal namespace.
func (s *server) scoped(r *http.Request, key string) string {
	if s.lanIP == "" && s.bindIP == "" {
		return key
	}
	return r.Host + "|" + key
}
