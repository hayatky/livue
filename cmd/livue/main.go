package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type session struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	URL        string `json:"whepUrl,omitempty"`
	expires    time.Time
	resource   *peer
	internalID string
}
type selection struct {
	Service int64  `json:"serviceId"`
	Quality string `json:"quality"`
	Codec   string `json:"codec"`
	Bitrate int    `json:"bitrateKbps"`
}

type stream struct {
	selection
	path, state string
	cancel      context.CancelFunc
	done        chan struct{}
	started     chan struct{} // closed when leaving starting
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type operation struct {
	id string
	selection
	expires time.Time
}

type server struct {
	httpPort, webrtcPort  string
	origin                string
	lanIP, tailIP, bindIP string
	source                source
	defaultCodec          string
	publish               func(context.Context, *stream)
	// Serialize changes of station, including waiting for the old encoder.
	change    sync.Mutex
	mu        sync.Mutex
	live      *stream
	viewers   map[string]*session
	pending   map[string]*peer
	keys      map[string]operation
	idleUntil time.Time
	closed    bool
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (s *server) channels(w http.ResponseWriter, r *http.Request) {
	list, err := s.source.channels(r.Context())
	if err != nil {
		w.WriteHeader(502)
		return
	}
	if s.source != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 800*time.Millisecond)
		defer cancel()
		var wg sync.WaitGroup
		for i := range list {
			wg.Add(1)
			go func() { defer wg.Done(); s.source.guide(ctx, &list[i]) }()
		}
		wg.Wait()
	}
	rates, err := json.Marshal(recommendedKbps)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Livue-Recommended-Kbps", string(rates))
	w.Header().Set("Livue-Codec", s.defaultCodec)
	respond(w, 200, list)
}

func publisherReady(ctx context.Context, name string) bool {
	var list struct {
		Items []struct {
			Name   string
			Ready  bool
			Tracks []string
		}
	}
	if getJSON(ctx, "http://127.0.0.1:9997/v3/paths/list", &list) != nil {
		return false
	}
	for _, p := range list.Items {
		if p.Name == name && p.Ready && len(p.Tracks) >= 2 {
			return true
		}
	}
	return false
}

func (s *server) run(ctx context.Context, f *stream) {
	defer close(f.done)
	defer f.cancel()
	start := time.Now()
	cmd := s.source.encoder(ctx, f.selection, f.path)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	exited := make(chan error, 1)
	go func() { exited <- cmd.Run() }()
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-exited:
			if ctx.Err() == nil {
				s.fail(f, "encoder stopped")
			}
			return
		case <-probe.Done():
			if ctx.Err() == nil {
				s.fail(f, "publisher timeout")
			}
			f.cancel()
			<-exited
			return
		case <-ticker.C:
			if publisherReady(probe, f.path) {
				s.setState(f, "ready")
				log.Printf("publisher ready in %d ms", time.Since(start).Milliseconds())
				<-exited
				if ctx.Err() == nil {
					s.fail(f, "encoder stopped")
				}
				return
			}
		}
	}
}

func (s *server) fail(f *stream, reason string) {
	log.Print(reason)
	s.setState(f, "failed")
}
func (s *server) setState(f *stream, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live != f {
		return
	}
	if f.state == "starting" {
		close(f.started)
	}
	f.state = state
	for _, v := range s.viewers {
		v.State = state
	}
}

func (s *server) waitForTuner(ctx context.Context, replacing bool) bool {
	if !replacing {
		return s.source.available(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	for !s.source.available(ctx) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return true
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var body selection
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	if body.Codec == "" {
		body.Codec = s.defaultCodec
	}
	if !validCodec(body.Codec) {
		w.WriteHeader(400)
		return
	}
	if body.Quality == "" {
		body.Quality = "720p"
	}
	if _, ok := profiles[body.Quality]; !ok || !slices.Contains([]int{0, 500, 1000, 1500, 2000, 2500, 5000, 8000}, body.Bitrate) {
		w.WriteHeader(400)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key != "" && !uuid.MatchString(key) {
		w.WriteHeader(400)
		return
	}
	if key != "" {
		key = s.scoped(r, key)
	}
	s.change.Lock()
	defer s.change.Unlock()
	if s.closed || r.Context().Err() != nil {
		w.WriteHeader(503)
		return
	}
	if op, ok := s.keys[key]; ok {
		if op.selection != body {
			w.WriteHeader(409)
			return
		}
		s.mu.Lock()
		v := s.viewers[op.id]
		if v == nil {
			s.mu.Unlock()
			w.WriteHeader(410)
			return
		}
		result := *v
		s.mu.Unlock()
		result.created(w)
		return
	}
	list, err := s.source.channels(r.Context())
	if err != nil {
		w.WriteHeader(502)
		return
	}
	if !slices.ContainsFunc(list, func(c channel) bool { return c.ID == body.Service }) {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	replacing := s.live != nil
	if s.live != nil && (s.live.state == "failed" || len(s.viewers) == 0 && !s.live.sameStream(body)) {
		old := s.live
		s.live = nil
		old.cancel()
		clear(s.viewers)
		clear(s.pending)
		s.mu.Unlock()
		<-old.done
		s.mu.Lock()
	}
	if s.live != nil && !s.live.sameStream(body) {
		if s.live.Service == body.Service {
			w.Header().Set("Livue-Quality", s.live.Quality)
			w.Header().Set("Livue-Codec", s.live.Codec)
			w.Header().Set("Livue-Bitrate-Kbps", strconv.Itoa(s.live.Bitrate))
		}
		s.mu.Unlock()
		w.WriteHeader(409)
		return
	}
	if s.live == nil {
		s.mu.Unlock()
		// After FFmpeg exits, mirakc may still be releasing our previous stream.
		if !s.waitForTuner(r.Context(), replacing) {
			w.WriteHeader(503)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		f := &stream{selection: body, path: rand.Text(), state: "starting", cancel: cancel,
			done: make(chan struct{}), started: make(chan struct{})}
		s.mu.Lock()
		s.live = f
		go s.publish(ctx, f)
	}
	v := &session{ID: rand.Text(), State: s.live.state, expires: time.Now().Add(30 * time.Second)}
	s.idleUntil = time.Time{}
	v.internalID = s.scoped(r, v.ID)
	s.viewers[v.internalID] = v
	if key != "" {
		s.keys[key] = operation{v.internalID, body, time.Now().Add(time.Minute)}
	}
	result := *v
	s.mu.Unlock()
	result.created(w)
}

func (result session) created(w http.ResponseWriter) {
	status := 202
	if result.State == "ready" {
		status = 201
	}
	result.send(w, status)
}

func (v session) send(w http.ResponseWriter, status int) {
	if v.State == "ready" {
		v.URL = "/api/sessions/" + v.ID + "/whep"
	}
	respond(w, status, v)
}

func (s *server) inspect(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	id := s.scoped(r, r.PathValue("id"))
	v := s.viewers[id]
	if r.Method == "GET" && r.URL.Query().Get("wait") == "ready" && v != nil && v.State == "starting" {
		f := s.live
		s.mu.Unlock()
		select {
		case <-f.started:
		case <-f.done:
		case <-r.Context().Done():
			return
		case <-time.After(10 * time.Second):
		}
		s.mu.Lock()
		v = s.viewers[id]
	}
	if v == nil {
		s.mu.Unlock()
		w.WriteHeader(404)
		return
	}
	if r.Method == "POST" {
		v.expires = time.Now().Add(30 * time.Second)
	}
	result := *v
	s.mu.Unlock()
	if r.Method == "POST" {
		w.WriteHeader(204)
		return
	}
	result.send(w, 200)
}

// A nil predicate removes all viewers during shutdown.
func (s *server) remove(match func(*session) bool) {
	s.detach(match, "")
}

func (s *server) detach(match func(*session) bool, requested string) bool {
	s.change.Lock()
	s.mu.Lock()
	if match == nil {
		s.closed = true
	}
	resources := map[string]*peer{}
	for id, v := range s.viewers {
		if match == nil || match(v) {
			delete(s.viewers, id)
			if v.resource != nil {
				v.resource.schedule(time.Now())
				s.pending[id] = v.resource
				resources[id] = v.resource
			}
		}
	}
	now := time.Now()
	for key, op := range s.keys {
		if s.viewers[op.id] == nil && !now.Before(op.expires) {
			delete(s.keys, key)
		}
	}
	var stopping *stream
	if len(s.viewers) == 0 && s.live != nil {
		if s.idleUntil.IsZero() {
			s.idleUntil = now.Add(10 * time.Second)
		}
		if match == nil || !now.Before(s.idleUntil) || s.live.state == "failed" {
			stopping, s.live = s.live, nil
			stopping.cancel()
		}
	}
	if s.live == nil || s.live.state == "failed" {
		clear(s.pending)
	} else if requested != "" {
		if p := s.pending[requested]; p != nil {
			resources[requested] = p
		}
	} else {
		for id, p := range s.pending {
			if p.generation != s.live.path {
				delete(s.pending, id)
				continue
			}
			if !now.Before(p.retryAt) {
				p.schedule(now)
				resources[id] = p
			}
		}
	}
	s.mu.Unlock()
	if stopping != nil {
		<-stopping.done
	}
	s.change.Unlock()
	ok := true
	for id, p := range resources {
		if requested == "" && match != nil {
			go s.release(id, p)
			continue
		}
		if !s.release(id, p) {
			ok = false
		}
	}
	return ok
}

func (s *server) handler() http.Handler { return s.entry(s.origin, s.tailIP) }

func (s *server) entry(origin, candidate string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/channels", s.channels)
	mux.HandleFunc("POST /api/sessions", s.create)
	mux.HandleFunc("GET /api/sessions/{id}", s.inspect)
	mux.HandleFunc("POST /api/sessions/{id}/heartbeat", s.inspect)
	mux.HandleFunc("DELETE /api/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := s.scoped(r, r.PathValue("id"))
		if !s.detach(func(v *session) bool { return v.internalID == id }, id) {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/sessions/{id}/whep", func(w http.ResponseWriter, r *http.Request) {
		ip := candidate
		if s.bindIP != "" {
			ip = s.directIP(r.Host)
		}
		s.whep(w, r, ip)
	})
	mux.HandleFunc("DELETE /api/sessions/{id}/whep/{peer}", s.disconnect)
	mux.Handle("GET /", http.FileServer(http.Dir("ui/dist")))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := origin
		if s.bindIP != "" {
			if s.directIP(r.Host) == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			expected = "http://" + r.Host
		}
		if !allowedRequest(r, expected) {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Method == "POST" {
			typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if r.URL.Path == "/api/sessions" && typ != "application/json" || strings.HasSuffix(r.URL.Path, "/whep") && typ != "application/sdp" {
				w.WriteHeader(415)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 65536)
		}
		mux.ServeHTTP(w, r)
	})
}

func newServer(src source) *server {
	s := &server{httpPort: "18080", webrtcPort: "8189", source: src, defaultCodec: "h264", viewers: map[string]*session{}, pending: map[string]*peer{}, keys: map[string]operation{}}
	s.publish = s.run
	return s
}

func validCodec(codec string) bool {
	return codec == "h264" || codec == "h265" || codec == "av1"
}

func port(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	n, err := strconv.ParseUint(value, 10, 16)
	if err != nil || n < 1024 || strconv.FormatUint(n, 10) != value {
		log.Fatalf("invalid %s: expected 1024-65535", key)
	}
	return value
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	s := newServer(source(strings.TrimRight(os.Getenv("MIRAKURUN_URL"), "/")))
	if codec := os.Getenv("LIVUE_VIDEO_CODEC"); codec != "" {
		if !validCodec(codec) {
			log.Fatal("invalid LIVUE_VIDEO_CODEC")
		}
		s.defaultCodec = codec
	}
	s.httpPort = port("LIVUE_HTTP_PORT", s.httpPort)
	s.webrtcPort = port("LIVUE_WEBRTC_PORT", s.webrtcPort)
	s.bindIP = os.Getenv("LIVUE_BIND_IP")
	s.origin = os.Getenv("LIVUE_ORIGIN")
	s.lanIP = os.Getenv("LIVUE_LAN_IP")
	s.tailIP = os.Getenv("LIVUE_TAILNET_IP")
	if !s.validEndpoints() {
		log.Fatal("invalid Livue listener configuration")
	}
	var servers []*http.Server
	start := func(addr string, h http.Handler) {
		srv := &http.Server{Addr: addr, Handler: h, ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
		servers = append(servers, srv)
		go func() {
			if err := srv.ListenAndServe(); err != http.ErrServerClosed {
				log.Fatal(err)
			}
		}()
	}
	if s.lanIP == "" || s.origin != "" {
		start(":8080", s.handler())
	}
	if s.lanIP != "" {
		start(":8081", s.entry("http://"+s.lanIP+":"+s.httpPort, s.lanIP))
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			s.remove(func(v *session) bool { return !now.Before(v.expires) })
		case <-ctx.Done():
			for _, srv := range servers {
				srv.Close()
			}
			s.remove(nil)
			return
		}
	}
}
