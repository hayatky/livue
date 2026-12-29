package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAvailableGR(t *testing.T) {
	const free = `{"types":["GR","BS"],"isFree":true,"isAvailable":true}`
	const busy = `{"types":["GR"],"isUsing":true,"isAvailable":true}`
	const bs = `{"types":["BS"],"isFree":true,"isAvailable":true}`
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"[" + busy + "," + free + "]", true}, {"[" + bs + "," + free + "]", true}, {"[" + bs + "," + busy + "]", false},
		{`[{"types":["GR"],"isAvailable":true,"isFree":true,"isFault":true}]`, false},
		{`[{"types":["GR"],"isFree":true}]`, false}, {`[{"types":["GR"],"isFree":false,"isUsing":false,"isAvailable":true,"users":[]}]`, true},
		{`[{"types":["GR"],"isFree":false,"isUsing":false,"isAvailable":true}]`, false},
		{`[{"types":["GR"],"isFree":false,"isUsing":false,"isAvailable":true,"users":[{}]}]`, false},
		{"[]", false}, {"null", false},
	} {
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
		got := source(fake.URL).available(t.Context())
		fake.Close()
		if got != tc.want {
			t.Errorf("%s: got %v", tc.body, got)
		}
	}
}

func TestGuideBackends(t *testing.T) {
	for _, backend := range []string{"mirakc", "Mirakurun"} {
		t.Run(backend, func(t *testing.T) {
			now := time.Now().UnixMilli()
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.RequestURI() {
				case "/api/services":
					fmt.Fprint(w, `[{"type":1,"id":3273601024,"networkId":32736,"serviceId":1024,"channel":{"type":"GR","channel":"27"}}]`)
				case "/api/services/3273601024/programs":
					if backend == "Mirakurun" {
						w.WriteHeader(404)
						return
					}
					fmt.Fprintf(w, `[{"name":"now","startAt":%d,"duration":120000},{"name":"next","startAt":%d}]`, now-60000, now+60000)
				case "/api/programs?networkId=32736&serviceId=1024":
					if backend != "Mirakurun" {
						t.Error("unexpected fallback")
					}
					fmt.Fprintf(w, `[{"networkId":32736,"serviceId":1024,"name":"now","startAt":%d,"duration":120000},{"networkId":32736,"serviceId":1024,"name":"next","startAt":%d},{"networkId":32737,"serviceId":1024,"name":"wrong","startAt":%d,"duration":120000}]`, now-60000, now+60000, now-60000)
				default:
					t.Error(r.URL)
					w.WriteHeader(400)
				}
			}))
			defer api.Close()
			src := source(api.URL)
			list, err := src.channels(t.Context())
			if err != nil || len(list) != 1 {
				t.Fatal(err, list)
			}
			c := list[0]
			src.guide(t.Context(), &c)
			if c.Current == nil || c.Current.Name != "now" || c.Next == nil || c.Next.Name != "next" {
				t.Fatal(c)
			}
		})
	}
}
