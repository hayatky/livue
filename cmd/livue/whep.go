package main

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"path"
)

const media = "http://127.0.0.1:8889"

func (s *server) whep(w http.ResponseWriter, r *http.Request, candidate string) {
	offer, err := io.ReadAll(r.Body)
	if err != nil || len(offer) == 0 {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	id := s.scoped(r, r.PathValue("id"))
	v := s.viewers[id]
	if v == nil || v.State != "ready" || v.resource != nil {
		s.mu.Unlock()
		w.WriteHeader(409)
		return
	}
	f := s.live
	s.mu.Unlock()

	// Finish the upstream request even if the browser leaves, so that we
	// can delete the peer using the Location in a late answer.
	prefix := "/" + f.path + "/whep"
	query := "owner=" + rand.Text()
	res, err := client.Post(media+prefix+"?"+query, "application/sdp", bytes.NewReader(offer))
	if err != nil {
		w.WriteHeader(502)
		return
	}
	defer res.Body.Close()
	loc, err := res.Location()
	if res.StatusCode != 201 || err != nil || loc.Path != prefix+"/"+path.Base(loc.Path) || path.Clean(loc.Path) != loc.Path {
		w.WriteHeader(502)
		return
	}
	p := &peer{resource: loc.Path, generation: f.path, query: query}
	answer, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if candidate != "" && err == nil && len(answer) <= 65536 {
		if s.bindIP != "" {
			answer = directCandidates(answer, candidate, s.webrtcPort)
		} else {
			answer = filterCandidates(answer, candidate, s.webrtcPort)
		}
		if answer == nil {
			p.close()
			w.WriteHeader(502)
			return
		}
	}
	s.mu.Lock()
	if err != nil || len(answer) > 65536 || r.Context().Err() != nil || s.live != f || s.viewers[id] != v || v.State != "ready" || v.resource != nil {
		s.mu.Unlock()
		p.close()
		w.WriteHeader(409)
		return
	}
	v.resource = p
	s.mu.Unlock()
	w.Header().Set("Location", "/api/sessions/"+v.ID+"/whep/"+path.Base(loc.Path))
	w.Header().Set("Content-Type", "application/sdp")
	w.WriteHeader(201)
	if _, err = w.Write(answer); err != nil {
		s.drop(id, path.Base(loc.Path))
	}
}

func (s *server) drop(id, secret string) bool {
	s.mu.Lock()
	p := s.pending[id]
	if v := s.viewers[id]; v != nil {
		p = v.resource
	}
	s.mu.Unlock()
	if p == nil || path.Base(p.resource) != secret {
		return true
	}
	return s.release(id, p)
}

func (s *server) disconnect(w http.ResponseWriter, r *http.Request) {
	if !s.drop(s.scoped(r, r.PathValue("id")), r.PathValue("peer")) {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}

// Docker forwards the published UDP port to MediaMTX. Its loopback ICE
// candidate is the template for the validated address used by the browser.
func directCandidates(answer []byte, ip, port string) []byte {
	return selectCandidates(answer, "127.0.0.1", ip, port)
}

func filterCandidates(answer []byte, ip, port string) []byte {
	return selectCandidates(answer, ip, ip, port)
}

func selectCandidates(answer []byte, source, target, port string) []byte {
	var out bytes.Buffer
	found := false
	for _, line := range bytes.SplitAfter(answer, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("a=candidate:")) {
			fields := bytes.Fields(line)
			if len(fields) < 8 || !bytes.EqualFold(fields[2], []byte("udp")) || string(fields[5]) != port || string(fields[6]) != "typ" || string(fields[7]) != "host" {
				continue
			}
			switch {
			case string(fields[4]) == source:
				if source != target {
					fields[4] = []byte(target)
					line = append(bytes.Join(fields, []byte(" ")), '\r', '\n')
				}
			case source == "127.0.0.1" && target == source && string(fields[4]) == "::1":
				// Optional compose.ipv6.yaml loopback candidate.
			default:
				continue
			}
			found = true
		}
		out.Write(line)
	}
	if !found {
		return nil
	}
	return out.Bytes()
}
