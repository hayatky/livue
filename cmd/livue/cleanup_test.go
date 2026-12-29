package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fakeMedia(t *testing.T, respond func(*http.Request) (int, string)) {
	t.Helper()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		code, body := respond(r)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
}

const apiID = "971d98a2-a376-4cac-a27a-1c701c946eee"
const target = `{"id":"` + apiID + `","query":"owner=target","state":"read","path":"generation"}`
const other = `{"id":"19c26c4d-8429-473f-9500-6594371a915f","query":"owner=other","state":"read","path":"generation"}`

func TestPeerRecovery(t *testing.T) {
	for _, mode := range []string{"temporary", "persistent", "wrong generation", "ambiguous", "kick ineffective", "incomplete", "empty query", "missing query"} {
		t.Run(mode, func(t *testing.T) {
			deletes, kicks := 0, 0
			fakeMedia(t, func(r *http.Request) (int, string) {
				switch r.Method {
				case "DELETE":
					deletes++
					if mode == "temporary" && deletes == 2 {
						return 204, ""
					}
					return 503, ""
				case "POST":
					kicks++
					if r.URL.String() != sessionsAPI+"kick/"+apiID {
						t.Fatal("wrong kick target")
					}
					return 200, ""
				case "GET":
					if mode == "temporary" {
						t.Fatal("unnecessary API call")
					}
					entry := target
					switch mode {
					case "empty query":
						entry = strings.Replace(entry, "owner=target", "", 1)
					case "missing query":
						entry = strings.Replace(entry, `"query":"owner=target",`, "", 1)
					case "wrong generation":
						entry = strings.Replace(entry, "generation", "previous", 1)
					case "ambiguous":
						entry = strings.Replace(other, "other", "target", 1) + "," + entry
					case "incomplete":
						return 200, `{"pageCount":2,"items":[]}`
					case "persistent":
						if kicks > 0 {
							return 200, `{"itemCount":1,"pageCount":1,"items":[` + other + `]}`
						}
					}
					return 200, fmt.Sprintf(`{"pageCount":1,"itemCount":%d,"items":[%s,%s]}`, 2+strings.Count(entry, "},{"), entry, other)
				}
				t.Fatal("unexpected request")
				return 500, ""
			})
			p := &peer{query: "owner=target", generation: "generation", resource: "/generation/whep/secret"}
			ok := p.close()
			if ok != (mode == "temporary" || mode == "persistent") || deletes != 2 {
				t.Errorf("closed %v, deletes %d", ok, deletes)
			}
			want := 0
			if mode == "persistent" || mode == "kick ineffective" {
				want = 1
			}
			if kicks != want {
				t.Errorf("kicks %d want %d", kicks, want)
			}
		})
	}
}

func TestRetryDetachedViewer(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	id := create(t, h, 1, "")
	keep := create(t, h, 1, "")
	p := &peer{resource: "/generation/whep/secret", generation: s.live.path, query: "owner=test"}
	s.mu.Lock()
	s.viewers[id].resource = p
	s.mu.Unlock()
	available := false
	fakeMedia(t, func(r *http.Request) (int, string) {
		if available && r.Method == "DELETE" && r.URL.Path == p.resource {
			return 204, ""
		}
		return 503, ""
	})
	base := "/api/sessions/" + id
	for _, url := range []string{base + "/whep/secret", base} {
		if call(h, "DELETE", url, "", "").Code != 503 {
			t.Fatal("unconfirmed release reported success")
		}
	}
	if s.pending[id] != p || s.viewers[id] != nil || s.viewers[keep] == nil {
		t.Fatal("lost pending ownership")
	}
	if call(h, "POST", base+"/heartbeat", "", "").Code != 404 {
		t.Fatal("revived detached viewer")
	}
	available = true
	if call(h, "DELETE", base, "", "").Code != 204 || s.pending[id] != nil {
		t.Fatal("did not recover pending viewer")
	}
}

func TestRetrySchedule(t *testing.T) {
	now := time.Now()
	p := &peer{}
	for _, delay := range []time.Duration{3, 6, 12, 24, 30, 30, 30} {
		p.schedule(now)
		if got := p.retryAt.Sub(now); got != delay*time.Second {
			t.Fatalf("delay %v, want %ds", got, delay)
		}
		now = p.retryAt
	}
}

func TestRecoverPendingPeer(t *testing.T) {
	s := testServer(t)
	h := s.handler()
	keep := create(t, h, 1, "")
	p := &peer{resource: "/generation/whep/secret", generation: s.live.path, retryDelay: 30 * time.Second, retryAt: time.Now().Add(-time.Second)}
	s.pending["old"] = p
	s.pending["stale"] = &peer{generation: "previous"}
	var calls atomic.Int32
	started := make(chan struct{})
	resume := make(chan struct{})
	fakeMedia(t, func(r *http.Request) (int, string) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-resume
		return 204, ""
	})
	sweep := func() { s.remove(func(*session) bool { return false }) }
	sweep()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(resume)
		t.Fatal("no retry")
	}
	for range 3 {
		sweep()
	}
	retryDone := make(chan int, 1)
	go func() { retryDone <- call(h, "DELETE", "/api/sessions/old", "", "").Code }()
	close(resume)
	if <-retryDone != 204 {
		t.Fatal("retry failed")
	}
	sweep()
	s.mu.Lock()
	defer s.mu.Unlock()
	if calls.Load() != 1 || len(s.pending) != 0 || s.viewers[keep] == nil {
		t.Fatal("wrong reader or redundant retry")
	}
}
