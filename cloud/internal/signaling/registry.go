// Package signaling exchanges ephemeral descriptions and pairs encrypted relay sockets.
package signaling

import (
	"compress/zlib"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	apiPrefix  = "/api/v1"
	codePrefix = "LX1."
	maxCode    = 32 << 10
	maxPairs   = 1024
	pairTTL    = 5 * time.Minute
)

type codeEnvelope struct {
	ID          string `json:"id"`
	Until       int64  `json:"until"`
	Description struct {
		Type string `json:"type"`
	} `json:"desc"`
}

type pair struct {
	extra   [2]string
	ticket  string
	offer   string
	answer  string
	expires time.Time
}

// Registry holds only pending SDP connection descriptions in memory.
type Registry struct {
	watch   map[watchKey]map[chan struct{}]struct{}
	waiting int
	mu      sync.Mutex
	pairs   map[string]pair
	hub     *relayHub
}

func NewRegistry() *Registry {
	return &Registry{watch: make(map[watchKey]map[chan struct{}]struct{}), hub: newHub(), pairs: make(map[string]pair)}
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil && len(b) == 24
}

func inspectCode(code, id, kind string, now time.Time) (time.Time, error) {
	code = strings.Join(strings.Fields(code), "")
	if len(code) > maxCode || !strings.HasPrefix(code, codePrefix) {
		return time.Time{}, errors.New("invalid connection code")
	}
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, codePrefix))
	if err != nil {
		return time.Time{}, errors.New("invalid connection code")
	}
	r, err := zlib.NewReader(strings.NewReader(string(compressed)))
	if err != nil {
		return time.Time{}, errors.New("invalid connection code")
	}
	raw, readErr := io.ReadAll(io.LimitReader(r, maxCode+1))
	closeErr := r.Close()
	if readErr != nil || closeErr != nil || len(raw) > maxCode {
		return time.Time{}, errors.New("invalid connection code")
	}
	var env codeEnvelope
	if json.Unmarshal(raw, &env) != nil || env.ID != id || env.Description.Type != kind || !validID(env.ID) {
		return time.Time{}, errors.New("connection code does not match this pairing")
	}
	expires := time.Unix(env.Until, 0)
	if !expires.After(now) || expires.After(now.Add(pairTTL+time.Second)) {
		return time.Time{}, errors.New("connection code is expired")
	}
	return expires, nil
}

func (r *Registry) cleanLocked(now time.Time) {
	for id, p := range r.pairs {
		if !now.Before(p.expires) {
			delete(r.pairs, id)
		}
	}
}

func (r *Registry) create(id, code string, now time.Time) int { return r.offer(id, code, now, nil) }
func (r *Registry) offer(id, code string, now time.Time, h http.Header) int {
	expires, err := inspectCode(code, id, "offer", now)
	if err != nil {
		return http.StatusBadRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanLocked(now)
	if _, ok := r.pairs[id]; ok {
		return http.StatusConflict
	}
	if len(r.pairs) >= maxPairs {
		return http.StatusServiceUnavailable
	}
	var ticket string
	if h != nil {
		ticket = rand.Text()
		h.Set(ticketHeader, ticket)
	}
	p := pair{offer: code, expires: expires, ticket: ticket}
	if h != nil && h.Get("LinkX-Lanes") == "2" {
		for i := range p.extra {
			p.extra[i] = rand.Text()
		}
		h.Set("LinkX-Data-Tickets", strings.Join(p.extra[:], ","))
	}
	r.pairs[id] = p
	r.notify(watchKey{id, "offer"})
	return http.StatusCreated
}

func (r *Registry) get(id, kind string, now time.Time) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanLocked(now)
	p, ok := r.pairs[id]
	if !ok {
		return "", false
	}
	if kind == "offer" {
		return p.offer, true
	}
	return p.answer, p.answer != ""
}

func (r *Registry) setAnswer(id, code string, now time.Time, h http.Header) int {
	expires, err := inspectCode(code, id, "answer", now)
	if err != nil {
		return http.StatusBadRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanLocked(now)
	p, ok := r.pairs[id]
	if !ok || !p.expires.Equal(expires) {
		return http.StatusNotFound
	}
	if p.answer != "" {
		return http.StatusConflict
	}
	if h != nil {
		budget := r.hub.pairBudget()
		if guest := r.hub.join(p.ticket, now, budget, false); guest != "" {
			h.Set(ticketHeader, guest)
			if h.Get("LinkX-Lanes") == "2" && p.extra[0] != "" {
				var extra [2]string
				for i, t := range p.extra {
					extra[i] = r.hub.join(t, now, budget, true)
					r.hub.attach(p.ticket, t, extra[i], i)
				}
				h.Set("LinkX-Data-Tickets", strings.Join(extra[:], ","))
			}
		}
	}
	p.ticket = ""
	p.extra = [2]string{}
	p.answer = code
	r.pairs[id] = p
	r.notify(watchKey{id, "answer"})
	return http.StatusNoContent
}

func (r *Registry) delete(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pairs, id)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if value != nil {
		_ = json.NewEncoder(w).Encode(value)
	}
}

func readCode(w http.ResponseWriter, req *http.Request) (string, error) {
	req.Body = http.MaxBytesReader(w, req.Body, maxCode+1024)
	defer req.Body.Close()
	var input struct {
		Code string `json:"code"`
	}
	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil || input.Code == "" || dec.Decode(new(any)) != io.EOF {
		return "", errors.New("invalid request")
	}
	return input.Code, nil
}

func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if req.URL.RawQuery != "" || req.URL.EscapedPath() != req.URL.Path {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	if req.URL.Path == apiPrefix+"/relay" {
		r.hub.ServeHTTP(w, req)
		return
	}
	var relayHeader http.Header
	if req.Header.Get("LinkX-Relay") == "1" {
		relayHeader = w.Header()
		if req.Header.Get("LinkX-Lanes") == "2" {
			relayHeader.Set("LinkX-Lanes", "2")
		}
	}
	if req.URL.Path == apiPrefix+"/health" {
		if req.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeJSON(w, http.StatusMethodNotAllowed, nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"service": "linkx-discovery", "status": "ok", "relay": "wss-v1"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(req.URL.Path, apiPrefix+"/pairs/"), "/")
	if !strings.HasPrefix(req.URL.Path, apiPrefix+"/pairs/") || len(parts) < 1 || len(parts) > 2 || !validID(parts[0]) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	id := parts[0]
	now := time.Now()
	if len(parts) == 1 && req.Method == http.MethodPost {
		code, err := readCode(w, req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
		status := r.offer(id, code, now, relayHeader)
		writeJSON(w, status, nil)
		return
	}
	if len(parts) == 1 && req.Method == http.MethodDelete {
		r.delete(id)
		writeJSON(w, http.StatusNoContent, nil)
		return
	}
	if len(parts) != 2 || (parts[1] != "offer" && parts[1] != "answer") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	kind := parts[1]
	if kind == "offer" && req.Method == http.MethodGet {
		code, ok := r.lookup(req.Context(), id, kind, req.Header.Get("LinkX-Wait") == "1")
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "pairing not found or expired"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"code": code})
		return
	}
	if kind == "answer" && req.Method == http.MethodPut {
		code, err := readCode(w, req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
		writeJSON(w, r.setAnswer(id, code, now, relayHeader), nil)
		return
	}
	if kind == "answer" && req.Method == http.MethodGet {
		code, ok := r.lookup(req.Context(), id, kind, req.Header.Get("LinkX-Wait") == "1")
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "answer not ready"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"code": code})
		return
	}
	w.Header().Set("Allow", "GET, POST, PUT, DELETE")
	writeJSON(w, http.StatusMethodNotAllowed, nil)
}
