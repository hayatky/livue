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

func (s *server) validEndpoints() bool {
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
	return s.origin != "" && err == nil && netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

// Only called after validating Host against the listener's fixed origin.
// The public session ID never contains the internal namespace.
func (s *server) scoped(r *http.Request, key string) string {
	if s.lanIP == "" {
		return key
	}
	return r.Host + "|" + key
}
