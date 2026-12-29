package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func testServer(t *testing.T) *server {
	t.Helper()
	s := newServer("")
	s.publish = func(ctx context.Context, f *stream) {
		defer close(f.done)
		s.setState(f, "ready")
		<-ctx.Done()
	}
	t.Cleanup(func() { s.remove(nil) })
	return s
}

func call(h http.Handler, method, path, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:18080"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func create(t *testing.T, h http.Handler, id int, key string) string {
	t.Helper()
	w := call(h, "POST", "/api/sessions", fmt.Sprintf(`{"serviceId":%d}`, id), key)
	var result session
	if (w.Code != 201 && w.Code != 202) || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.ID == "" {
		t.Errorf("create returned %d", w.Code)
	}
	return result.ID
}

func TestConcurrentRetry(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	const key = "f38feb90-604b-4324-a048-7f52d2471a6e"
	var wg sync.WaitGroup
	var ids [10]string
	for i := range ids {
		wg.Add(1)
		go func() { defer wg.Done(); ids[i] = create(t, h, 1, key) }()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatal("retry created another viewer")
		}
	}
	if len(s.viewers) != 1 {
		t.Fatal("leaked viewer")
	}
	call(h, "DELETE", "/api/sessions/"+ids[0], "", "")
	for id, status := range map[int]int{1: 410, 2: 409} {
		if w := call(h, "POST", "/api/sessions", fmt.Sprintf(`{"serviceId":%d}`, id), key); w.Code != status {
			t.Errorf("got %d want %d", w.Code, status)
		}
	}
	op := s.keys[key]
	op.expires = time.Now().Add(-time.Second)
	s.keys[key] = op
	s.remove(func(*session) bool { return false })
	if len(s.keys) != 0 {
		t.Fatal("stale operation retained")
	}
}

func TestShareSwitchAndExpiry(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	a := create(t, h, 1, "")
	first := s.live
	b := create(t, h, 1, "")
	if a == b || first != s.live {
		t.Fatal("expected two viewers of one stream")
	}
	for range 2 {
		if call(h, "DELETE", "/api/sessions/"+a, "", "").Code != 204 {
			t.Fatal("delete")
		}
	}
	if call(h, "POST", "/api/sessions", `{"serviceId":2}`, "").Code != 409 {
		t.Fatal("stole another viewer's stream")
	}
	if call(h, "POST", "/api/sessions/"+b+"/heartbeat", "", "").Code != 204 {
		t.Fatal("remaining viewer lost")
	}
	call(h, "DELETE", "/api/sessions/"+b, "", "")
	if s.idleUntil.IsZero() {
		t.Fatal("missing grace period")
	}
	c := create(t, h, 2, "")
	select {
	case <-first.done:
	default:
		t.Fatal("old process not reaped")
	}
	if !s.idleUntil.IsZero() || s.live.Service != 2 {
		t.Fatal("stale shutdown deadline")
	}
	s.remove(func(v *session) bool { return v.expires.Before(time.Now().Add(31 * time.Second)) })
	if call(h, "GET", "/api/sessions/"+c, "", "").Code != 404 {
		t.Fatal("expired viewer retained")
	}
	s.idleUntil = time.Now().Add(-time.Second)
	s.remove(func(*session) bool { return false })
	if s.live != nil {
		t.Fatal("unwatched stream still running")
	}
}

func TestRejectRequests(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	for _, tc := range []struct {
		host, origin, content string
		want                  int
	}{
		{"other.test", "", "application/json", 403},
		{"localhost", "https://other.test", "application/json", 403},
		{"localhost", "", "text/plain", 415},
		{"localhost", "", "application/json", 400},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/api/sessions", strings.NewReader(`{"serviceId":99}`))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", tc.content)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("got %d want %d", w.Code, tc.want)
		}
	}
}

func TestServicesAndBusyTuner(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/services":
			fmt.Fprint(w, `[
 {"type":1,"id":3273601025,"remoteControlKeyId":1,"channel":{"type":"GR","channel":"27"}},
 {"type":1,"id":3273601024,"remoteControlKeyId":1,"channel":{"type":"GR","channel":"27"}},
 {"type":1,"id":3273701032,"remoteControlKeyId":1,"channel":{"type":"GR","channel":"26"}},
 {"type":1,"id":5,"channel":{"type":"BS","channel":"1"}}]`)
		case "/api/tuners":
			fmt.Fprint(w, `[{"types":["GR"],"isAvailable":true,"isUsing":true}]`)
		default:
			w.WriteHeader(503)
		}
	}))
	defer api.Close()
	s := testServer(t)
	s.source = source(api.URL)
	h := s.handler()
	w := call(h, "GET", "/api/channels", "", "")
	var list []channel
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 2 || list[0].ID != 3273601024 || list[0].Current != nil {
		t.Fatal("unexpected channels")
	}
	if call(h, "POST", "/api/sessions", `{"serviceId":3273601024}`, "").Code != 503 || s.live != nil {
		t.Fatal("used busy tuner")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestLateAnswerAfterSwitch(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	id := create(t, h, 1, "")
	s.setState(s.live, "ready")
	oldPath := "/" + s.live.path + "/whep/peer"
	pending := make(chan struct{})
	resume := make(chan struct{})
	deleted := make(chan string, 1)
	prev := client.Transport
	t.Cleanup(func() { client.Transport = prev })
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		status := 201
		if r.Method == "POST" {
			close(pending)
			<-resume
		} else {
			deleted <- r.URL.Path
			status = 204
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{oldPath}}, Body: http.NoBody, Request: r}, nil
	})
	answer := make(chan int, 1)
	go func() {
		req := httptest.NewRequest("POST", "http://localhost/api/sessions/"+id+"/whep", strings.NewReader("offer"))
		req.Header.Set("Content-Type", "application/sdp")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		answer <- w.Code
	}()
	<-pending
	call(h, "DELETE", "/api/sessions/"+id, "", "")
	next := create(t, h, 2, "")
	close(resume)
	if <-answer != 409 {
		t.Fatal("accepted old answer")
	}
	select {
	case p := <-deleted:
		if p != oldPath {
			t.Fatal("deleted wrong peer")
		}
	default:
		t.Fatal("old peer not deleted")
	}
	if s.viewers[next].resource != nil {
		t.Fatal("attached stale peer to new viewer")
	}
}

func TestQualitySwitch(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	const key = "f38feb90-604b-4324-a048-7f52d2471a6e"
	a := create(t, h, 1, key)
	if s.live.Quality != "720p" {
		t.Fatal("wrong default")
	}
	post := func(q, k string) *httptest.ResponseRecorder {
		return call(h, "POST", "/api/sessions", fmt.Sprintf(`{"serviceId":1,"quality":%q}`, q), k)
	}
	if post("2160p", "").Code != 400 || post("540p", key).Code != 409 {
		t.Fatal("accepted invalid or mismatched request")
	}
	if w := post("1080p", ""); w.Code != 409 || w.Header().Get("Livue-Quality") != "720p" {
		t.Fatal("missing shared quality")
	}
	old := s.live
	call(h, "DELETE", "/api/sessions/"+a, "", "")
	if w := post("1080p", ""); (w.Code != 201 && w.Code != 202) || s.live.Quality != "1080p" || s.live == old {
		t.Fatal("did not replace idle stream")
	}
}

func TestCodecSwitch(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	const key = "f38feb90-604b-4324-a048-7f52d2471a6e"
	post := func(codec, k string) *httptest.ResponseRecorder {
		return call(h, "POST", "/api/sessions", fmt.Sprintf(`{"serviceId":1,"codec":%q}`, codec), k)
	}
	if post("vp9", "").Code != 400 {
		t.Fatal("accepted invalid codec")
	}
	id := create(t, h, 1, key)
	if s.live.Codec != "h264" || post("av1", key).Code != 409 {
		t.Fatal("unexpected default or key reuse")
	}
	if w := post("h265", ""); w.Code != 409 || w.Header().Get("Livue-Codec") != "h264" {
		t.Fatal("missing active codec")
	}
	call(h, "DELETE", "/api/sessions/"+id, "", "")
	if w := post("av1", ""); (w.Code != 201 && w.Code != 202) || s.live.Codec != "av1" {
		t.Fatal("codec unchanged")
	}
}

func TestBitrate(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	post := func(rate int, key string) *httptest.ResponseRecorder {
		return call(h, "POST", "/api/sessions", fmt.Sprintf(`{"serviceId":1,"bitrateKbps":%d}`, rate), key)
	}
	for _, r := range []int{-1, 499, 3000, 8001} {
		if post(r, "").Code != 400 {
			t.Fatalf("accepted %d", r)
		}
	}
	for _, r := range []int{0, 500, 1000, 1500, 2000, 2500, 5000, 8000} {
		w := post(r, "")
		var v session
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.ID == "" {
			t.Fatalf("rejected %d", r)
		}
		expected := r
		if r == 0 {
			expected = recommendedKbps["720p"]["h264"]
		}
		cmd := source("").encoder(t.Context(), s.live.selection, "test")
		args := strings.Join(cmd.Args, " ")
		if !strings.Contains(args, fmt.Sprintf("-b:v %dk -maxrate %dk -bufsize %dk", expected, expected, expected/2)) {
			t.Fatal(args)
		}
		call(h, "DELETE", "/api/sessions/"+v.ID, "", "")
	}
	const key = "f38feb90-604b-4324-a048-7f52d2471a6e"
	create(t, h, 1, key)
	if post(500, key).Code != 409 {
		t.Fatal("key reused with another bitrate")
	}
	if w := post(0, ""); w.Code != 201 && w.Code != 202 {
		t.Fatal("equal effective bitrate should share")
	}
	if w := post(8000, ""); w.Code != 409 || w.Header().Get("Livue-Bitrate-Kbps") != "0" {
		t.Fatal("lost active rate")
	}
}

func TestRecommendedRates(t *testing.T) {
	h := testServer(t).handler()
	w := call(h, "GET", "/api/channels", "", "")
	var rates map[string]map[string]int
	if err := json.Unmarshal([]byte(w.Header().Get("Livue-Recommended-Kbps")), &rates); err != nil {
		t.Fatal(err)
	}
	for quality := range profiles {
		for _, codec := range []string{"h264", "h265", "av1"} {
			sel := selection{Service: 1, Quality: quality, Codec: codec}
			rate := rates[quality][codec]
			if rate <= 0 || sel.kbps() != rate {
				t.Fatalf("invalid recommendation for %s %s", quality, codec)
			}
			manual := sel
			manual.Bitrate = rate
			if !sel.sameStream(manual) {
				t.Fatalf("equivalent rates differ for %s %s", quality, codec)
			}
			manual.Bitrate = 8000
			if manual.kbps() != 8000 || sel.sameStream(manual) {
				t.Fatal("manual rate ignored")
			}
		}
	}
}

func TestAV1Headroom(t *testing.T) {
	for _, test := range []struct {
		quality string
		rate    int
		speed   string
	}{
		{"720p", 8000, "7"},
		{"1080p", 0, "7"},
		{"1080p", 5000, "7"},
		{"1080p", 8000, "8"},
	} {
		sel := selection{Service: 1, Quality: test.quality, Codec: "av1", Bitrate: test.rate}
		args := strings.Join(source("").encoder(t.Context(), sel, "test").Args, " ")
		if !strings.Contains(args, "-cpu-used "+test.speed+" ") || !strings.Contains(args, fmt.Sprintf("-b:v %dk ", sel.kbps())) {
			t.Errorf("%+v: %s", test, args)
		}
	}
}

// Observe the point where inspect has released the lock to wait for readiness.
type waitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *waitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestWaitForPublisher(t *testing.T) {
	for _, state := range []string{"ready", "failed", "deleted"} {
		t.Run(state, func(t *testing.T) {
			s := testServer(t)
			s.publish = func(ctx context.Context, f *stream) { defer close(f.done); <-ctx.Done() }
			h := s.handler()
			id := create(t, h, 1, "")
			url := "/api/sessions/" + id
			if w := call(h, "GET", url, "", ""); !strings.Contains(w.Body.String(), `"state":"starting"`) {
				t.Fatal(w.Body.String())
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			c := &waitContext{Context: ctx, waiting: make(chan struct{})}
			r := httptest.NewRequestWithContext(c, "GET", "http://localhost"+url+"?wait=ready", nil)
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); h.ServeHTTP(w, r) }()
			select {
			case <-c.waiting:
			case <-done:
				t.Fatal("returned before publisher was ready")
			case <-ctx.Done():
				t.Fatal("did not wait")
			}
			if state == "deleted" {
				call(h, "DELETE", url, "", "")
				create(t, h, 2, "")
			} else {
				s.setState(s.live, state)
			}
			<-done
			if state == "deleted" {
				if w.Code != 404 {
					t.Fatal(w.Code)
				}
				return
			}
			var v session
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.State != state || (v.URL != "") != (state == "ready") {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestWaitForTunerOnlyDuringReplacement(t *testing.T) {
	s := newServer("http://mirakc")
	calls := 0
	fakeMedia(t, func(r *http.Request) (int, string) {
		calls++
		if calls <= 2 {
			return 200, `[{"types":["GR"],"isAvailable":true,"isUsing":true}]`
		}
		return 200, `[{"types":["GR"],"isAvailable":true,"isFree":true}]`
	})
	if s.waitForTuner(t.Context(), false) || calls != 1 {
		t.Fatal("unexpected retry on initial tune")
	}
	if !s.waitForTuner(t.Context(), true) || calls != 3 {
		t.Fatal("did not wait for release after a switch")
	}
}
