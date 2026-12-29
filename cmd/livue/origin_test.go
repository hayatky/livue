package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const serveHost = "tv.example.ts.net"
const trusted = "https://" + serveHost

func TestServeOrigin(t *testing.T) {
	if !validOrigin(trusted) {
		t.Fatal("rejected canonical origin")
	}
	for _, s := range []string{"http://" + serveHost, "https://TV.example.ts.net", trusted + "/", trusted + ":443", trusted + "?a", trusted + "#fragment", trusted + ".evil", "https://u@" + serveHost, "https://localhost", "https://-tv.example.ts.net", "https://" + strings.Repeat("a", 64) + ".example.ts.net", " " + trusted, trusted + "\n"} {
		if validOrigin(s) {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestServeRequests(t *testing.T) {
	s := testServer(t)
	s.origin = trusted
	h := s.handler()
	for _, tc := range []struct {
		method, host, origin string
		status               int
	}{
		{"GET", serveHost, "", 200}, {"HEAD", serveHost, "", 200}, {"GET", serveHost, trusted, 200},
		{"GET", "127.0.0.1:18080", "", 403}, {"GET", "evil.ts.net", "", 403},
		{"GET", serveHost, "https://other.example.ts.net", 403},
		{"POST", serveHost, "", 403}, {"DELETE", serveHost, "", 403},
		{"POST", serveHost, "null", 403}, {"POST", serveHost, "http://" + serveHost, 403},
		{"POST", serveHost + ":443", trusted, 403}, {"POST", "localhost", trusted, 403},
		{"POST", serveHost, "duplicate", 403},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/channels", nil)
		r.Header.Set("Forwarded", "host="+serveHost+";proto=https")
		r.Header.Set("X-Forwarded-Host", serveHost)
		r.Header.Set("X-Forwarded-Proto", "https")
		if tc.origin == "duplicate" {
			r.Header["Origin"] = []string{trusted, "https://evil.test"}
		} else if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}

func TestServeWHEP(t *testing.T) {
	s := testServer(t)
	s.origin = trusted
	h := s.handler()
	send := func(method, path, body, typ string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+serveHost+path, strings.NewReader(body))
		r.Header.Set("Origin", trusted)
		r.Header.Set("Content-Type", typ)
		r.Header.Set("X-Forwarded-Host", "evil.test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := send("POST", "/api/sessions", `{"serviceId":1}`, "application/json")
	var v session
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.ID == "" {
		t.Fatal("create")
	}
	s.setState(s.live, "ready")
	base := "/api/sessions/" + v.ID
	if json.Unmarshal(send("GET", base, "", "").Body.Bytes(), &v) != nil || v.URL != base+"/whep" {
		t.Fatal("relative WHEP URL")
	}
	prev := client.Transport
	t.Cleanup(func() { client.Transport = prev })
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		status := 201
		if r.Method == "DELETE" {
			status = 204
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{r.URL.Path + "/peer"}}, Request: r, Body: io.NopCloser(strings.NewReader("answer"))}, nil
	})
	w = send("POST", v.URL, "offer", "application/sdp")
	loc := w.Header().Get("Location")
	if w.Code != 201 || loc != v.URL+"/peer" || send("DELETE", loc, "", "").Code != 204 || send("DELETE", base, "", "").Code != 204 {
		t.Fatal("WHEP lifecycle")
	}
}
