package main

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"
)

const sessionsAPI = "http://127.0.0.1:9997/v3/webrtcsessions/"

// The Location secret is not the API session ID. Only use an API ID
// obtained by matching our per-offer query and publisher generation.
type peer struct {
	resource, generation, query string
	// Protected by server.mu while pending.
	retryAt    time.Time
	retryDelay time.Duration
	mu         sync.Mutex
	running    chan struct{}
	closed     bool
}

// Called with server.mu held. Reserve the next slot before starting
// network I/O so multiple sweeps cannot schedule the same attempt.
func (p *peer) schedule(now time.Time) {
	if p.retryDelay == 0 {
		p.retryDelay = 3 * time.Second
	} else {
		p.retryDelay = min(2*p.retryDelay, 30*time.Second)
	}
	p.retryAt = now.Add(p.retryDelay)
}

func command(ctx context.Context, method, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode >= 200 && res.StatusCode < 300
}

func (p *peer) lookup(ctx context.Context) (string, bool) {
	var list struct {
		PageCount, ItemCount int
		Items                []struct{ ID, State, Path, Query string }
	}
	if getJSON(ctx, sessionsAPI+"list?itemsPerPage=1000", &list) != nil || list.Items == nil || list.PageCount > 1 || len(list.Items) != list.ItemCount {
		return "", false
	}
	var id string
	for _, item := range list.Items {
		if item.Path == p.generation && item.State == "read" && item.Query == "" {
			// Without the owner marker this could be the very reader we seek.
			return "", false
		}
		if item.Query != p.query {
			continue
		}
		if id != "" || item.State != "read" || item.Path != p.generation || !uuid.MatchString(item.ID) {
			return "", false
		}
		id = item.ID
	}
	return id, true
}

func (p *peer) close() bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return true
	}
	if done := p.running; done != nil {
		p.mu.Unlock()
		<-done
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.closed
	}
	p.running = make(chan struct{})
	p.mu.Unlock()
	ok := p.terminate()
	p.mu.Lock()
	p.closed = ok
	close(p.running)
	p.running = nil
	p.mu.Unlock()
	return ok
}

func (p *peer) terminate() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		if i > 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if command(ctx, "DELETE", media+p.resource) {
			return true
		}
	}
	id, ok := p.lookup(ctx)
	if ok && id != "" {
		command(ctx, "POST", sessionsAPI+"kick/"+id)
		id, ok = p.lookup(ctx)
	}
	if !ok || id != "" {
		log.Print("could not confirm WebRTC disconnection")
		return false
	}
	return true
}

// Keep a failed deletion addressable by viewer ID for a subsequent
// DELETE, independently of the viewer's right to watch.
func (s *server) release(id string, p *peer) bool {
	if !p.close() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending[id] == p {
		delete(s.pending, id)
	}
	if v := s.viewers[id]; v != nil && v.resource == p {
		v.resource = nil
	}
	return true
}
