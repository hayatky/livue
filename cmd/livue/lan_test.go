package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const lanIP = "192.168.45.6"
const tailIP = "100.90.80.70"
const lanHost = lanIP + ":18080"
const lanOrigin = "http://" + lanHost

const directHost = tailIP + ":18080"
const directOrigin = "http://" + directHost

func TestEndpoints(t *testing.T) {
	for _, tc := range []struct {
		lan, ip, origin string
		want            bool
	}{
		{"", "", "", true}, {lanIP, "", "", true}, {"", tailIP, trusted, true}, {lanIP, tailIP, trusted, true},
		{"", tailIP, directOrigin, true}, {lanIP, tailIP, directOrigin, true},
		{"", "", directOrigin, false}, {lanIP, tailIP, lanOrigin, false},
		{"", tailIP, directOrigin + "/", false}, {"", tailIP, "http://" + tailIP + ":8080", false},
		{"0.0.0.0", "", "", false}, {"127.0.0.1", "", "", false}, {"::1", "", "", false},
		{tailIP, "", "", false}, {lanIP, "", trusted, false}, {lanIP, lanIP, trusted, false}, {lanIP, tailIP, "", false},
	} {
		s := &server{httpPort: "18080", lanIP: tc.lan, tailIP: tc.ip, origin: tc.origin}
		if s.validEndpoints() != tc.want {
			t.Errorf("unexpected validation %+v", tc)
		}
	}
}

func TestSeparateEntrances(t *testing.T) {
	t.Run("Shared", func(t *testing.T) { testSeparateEntrances(t, directHost, "") })
	t.Run("Serve", func(t *testing.T) { testSeparateEntrances(t, serveHost, trusted) })
	t.Run("HTTP", func(t *testing.T) { testSeparateEntrances(t, directHost, directOrigin) })
}

func testSeparateEntrances(t *testing.T, host, origin string) {
	s := testServer(t)
	s.origin, s.tailIP, s.lanIP = origin, tailIP, lanIP
	type route struct {
		h                           http.Handler
		host, origin, ip, base, loc string
	}
	routes := []route{{s.handler(), host, origin, tailIP, "", ""}, {s.entry(lanOrigin, lanIP), lanHost, lanOrigin, lanIP, "", ""}}
	shared := origin == ""
	if shared {
		s.bindIP, s.lanIP, s.tailIP = "0.0.0.0", "", ""
		routes[0].origin = directOrigin
		routes[0].h = s.handler()
		routes[1].h = routes[0].h
	}
	send := func(r route, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://"+r.host+path, strings.NewReader(body))
		req.Header.Set("Origin", r.origin)
		req.Header.Set("Idempotency-Key", "dec87786-4196-457a-a74d-e7b959021187")
		req.Header.Set("Content-Type", "application/json")
		if strings.HasSuffix(path, "/whep") {
			req.Header.Set("Content-Type", "application/sdp")
		}
		req.Header.Set("Forwarded", "host="+serveHost+";proto=https")
		req.Header.Set("X-Forwarded-Host", lanHost)
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, req)
		return w
	}
	deletes := 0
	prev := client.Transport
	t.Cleanup(func() { client.Transport = prev })
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		code := 201
		if r.Method == "DELETE" {
			deletes++
			code = 204
		}
		body := "v=0\r\na=candidate:1 1 udp 99 " + tailIP + " 8189 typ host\r\na=candidate:2 1 udp 98 " + lanIP + " 8189 typ host\r\na=end-of-candidates\r\n"
		if shared {
			body = "v=0\r\na=candidate:1 1 udp 99 127.0.0.1 8189 typ host\r\na=end-of-candidates\r\n"
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Location": []string{r.URL.Path + "/" + r.URL.Query().Get("owner")}}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	var first *stream
	for i, r := range routes {
		other := routes[1-i]
		badRoutes := []route{{h: r.h, host: r.host, origin: other.origin}, {h: r.h, host: other.host, origin: r.origin}}
		if !shared {
			badRoutes = append(badRoutes, route{h: r.h, host: other.host, origin: other.origin})
		}
		for _, bad := range badRoutes {
			if send(bad, "GET", "/api/channels", "").Code != 403 {
				t.Fatal("accepted mismatched entrance")
			}
		}
		w := send(r, "POST", "/api/sessions", `{"serviceId":1}`)
		var v session
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.ID == "" {
			t.Fatal("session not created")
		}
		if i == 0 {
			first = s.live
			s.setState(first, "ready")
		} else if first != s.live {
			t.Fatal("duplicate publisher")
		}
		base := "/api/sessions/" + v.ID
		if send(other, "GET", base, "").Code != 404 || send(other, "POST", base+"/heartbeat", "").Code != 404 || send(other, "POST", base+"/whep", "offer").Code != 409 {
			t.Fatal("session crossed entrances")
		}
		answer := send(r, "POST", base+"/whep", "offer")
		if answer.Code != 201 || !strings.Contains(answer.Body.String(), r.ip) || strings.Contains(answer.Body.String(), other.ip) {
			t.Fatal("wrong candidate")
		}
		routes[i].base, routes[i].loc = base, answer.Header().Get("Location")
	}
	if routes[0].base == routes[1].base {
		t.Fatal("shared idempotency key")
	}
	for i, r := range routes {
		other := routes[1-i]
		send(other, "DELETE", r.loc, "")
		send(other, "DELETE", r.base, "")
		if deletes != i || send(r, "GET", r.base, "").Code != 200 {
			t.Fatal("foreign delete")
		}
		send(r, "DELETE", r.loc, "")
		send(r, "DELETE", r.base, "")
		if deletes != i+1 || send(r, "GET", r.base, "").Code != 404 {
			t.Fatal("own delete")
		}
	}
	if filterCandidates([]byte("a=candidate:1 1 udp 1 "+tailIP+" 8189 typ host\r\n"), lanIP, "8189") != nil {
		t.Fatal("unexpected fallback")
	}
}

func TestConfiguredPorts(t *testing.T) {
	s := newServer("")
	s.httpPort = "19080"
	s.tailIP = tailIP
	s.origin = "http://" + tailIP + ":19080"
	if !s.validEndpoints() {
		t.Fatal("configured origin rejected")
	}
	s.origin = directOrigin
	if s.validEndpoints() {
		t.Fatal("default port still allowed")
	}
	answer := []byte("a=candidate:1 1 udp 99 " + lanIP + " 8189 typ host\r\na=candidate:2 1 udp 98 " + lanIP + " 9190 typ host\r\n")
	got := string(filterCandidates(answer, lanIP, "9190"))
	if !strings.Contains(got, " 9190 ") || strings.Contains(got, " 8189 ") {
		t.Fatal(got)
	}
}

func TestDirectHTTP(t *testing.T) {
	s := testServer(t)
	s.bindIP = "0.0.0.0"
	h := s.handler()
	for _, host := range []string{"localhost:18080", "127.0.0.1:18080", lanHost, directHost} {
		r := httptest.NewRequest("GET", "http://"+host+"/api/channels", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d", host, w.Code)
		}
	}
	for _, tc := range []struct{ host, origin, site string }{
		{"example.org:18080", "http://example.org:18080", ""},
		{"8.8.8.8:18080", "http://8.8.8.8:18080", ""},
		{"0.0.0.0:18080", "http://0.0.0.0:18080", ""},
		{"localhost:8080", "http://localhost:8080", ""},
		{lanHost, directOrigin, ""}, {lanHost, "", ""}, {lanHost, "null", ""},
		{lanHost, lanOrigin, "cross-site"},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/api/sessions", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("Sec-Fetch-Site", tc.site)
		r.Header.Set("X-Forwarded-Host", lanHost)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("accepted %+v: %d", tc, w.Code)
		}
	}
	for _, ip := range []string{"127.0.0.1", lanIP, tailIP} {
		s.bindIP = ip
		if !s.validEndpoints() || s.directIP(ip+":18080") != ip || (ip != lanIP && s.directIP(lanHost) != "") {
			t.Errorf("bind %s", ip)
		}
	}
	for _, ip := range []string{"localhost", "::", "8.8.8.8", "127.0.0.1:1234"} {
		s.bindIP = ip
		if s.validEndpoints() {
			t.Errorf("invalid bind %s", ip)
		}
	}
}

func TestDirectCandidates(t *testing.T) {
	in := []byte("v=0\r\na=candidate:1 1 udp 99 127.0.0.1 9190 typ host generation 0\r\na=candidate:2 1 udp 98 ::1 9190 typ host\r\na=end-of-candidates\r\n")
	want := "v=0\r\na=candidate:1 1 udp 99 " + tailIP + " 9190 typ host generation 0\r\na=end-of-candidates\r\n"
	if got := string(directCandidates(in, tailIP, "9190")); got != want {
		t.Errorf("got %q", got)
	}
	if string(directCandidates(in, "127.0.0.1", "9190")) != string(in) || directCandidates(in, lanIP, "8189") != nil {
		t.Fatal("wrong local candidate or port")
	}
}
