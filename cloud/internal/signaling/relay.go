package signaling

import (
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"
)

const ticketHeader = "LinkX-Relay-Ticket"

// A ticket is returned only on the successful POST/PUT, never on a GET.
// The relay cannot dial a destination. Each slot has exactly one opposite end.
type slot struct {
	room    *room
	side    int
	expires time.Time
}
type room struct {
	repair  [2]*room
	parent  *room
	tickets [2]string
	claimed [2]bool
	closed  bool
	budget  *rate.Limiter
	data    bool
	sockets [2]*websocket.Conn
	ready   chan struct{}
}
type relayHub struct {
	leases      map[string]slot
	fair        fairQueue
	mu          sync.Mutex
	pending     map[string]slot
	sockets     chan struct{}
	bandwidth   *rate.Limiter
	pairRate    int
	dataSockets chan struct{}
}

func newHub() *relayHub {
	total := capMiB("LINKX_RELAY_TOTAL_MIB", 1)
	return &relayHub{leases: make(map[string]slot), pending: make(map[string]slot), sockets: make(chan struct{}, 48), dataSockets: make(chan struct{}, 96), bandwidth: rate.NewLimiter(rate.Limit(total), 128<<10), pairRate: min(total, capMiB("LINKX_RELAY_PAIR_MIB", total>>20))}
}
func capMiB(name string, fallback int) int {
	n, e := strconv.Atoi(os.Getenv(name))
	if e != nil || n < 1 || n > 256 {
		n = fallback
	}
	return n << 20
}
func (h *relayHub) pairBudget() *rate.Limiter {
	return rate.NewLimiter(rate.Limit(h.pairRate), 128<<10)
}
func (h *relayHub) prune(now time.Time) {
	for token, s := range h.pending {
		if !s.expires.After(now) {
			delete(h.pending, token)
		}
	}
}
func (h *relayHub) match(host string, now time.Time) string {
	return h.join(host, now, h.pairBudget(), false)
}
func (h *relayHub) join(host string, now time.Time, budget *rate.Limiter, data bool) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prune(now)
	if host == "" || len(h.pending) >= 6*maxPairs {
		return ""
	}
	guest := rand.Text()
	r := &room{budget: budget, data: data, ready: make(chan struct{})}
	deadline := now.Add(time.Minute)
	h.pending[host] = slot{r, 0, deadline}
	h.pending[guest] = slot{r, 1, deadline}
	return guest
}
func (h *relayHub) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	token, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if ok && req.Method == http.MethodPost && req.Header.Get("Origin") == "" {
		h.renew(w, req, token)
		return
	}
	if !ok || req.Method != http.MethodGet || req.Header.Get("Origin") != "" || !websocketUpgrade(req) {
		http.Error(w, "relay authorization required", http.StatusForbidden)
		return
	}
	h.mu.Lock()
	h.prune(time.Now())
	s, ok := h.pending[token]
	delete(h.pending, token)
	if ok && s.room.parent != nil {
		ok = !s.room.closed && !s.room.parent.closed && !s.room.claimed[s.side]
		if ok {
			s.room.claimed[s.side] = true
		}
	}
	h.mu.Unlock()
	if !ok {
		http.Error(w, "invalid or expired ticket", http.StatusForbidden)
		return
	}
	if s.room.parent != nil {
		defer h.expireRepair(s.room)
	}
	slots := h.sockets
	if s.room.data {
		slots = h.dataSockets
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		http.Error(w, "relay busy", 503)
		return
	}
	if !s.room.data && req.Header.Get("LinkX-Lane-Repair") == "1" {
		defer h.register(s, w)()
	}
	c, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 10)
	h.mu.Lock()
	r := s.room
	r.sockets[s.side] = c
	if r.sockets[1-s.side] != nil {
		close(r.ready)
	}
	h.mu.Unlock()
	select {
	case <-r.ready:
	case <-time.After(16 * time.Second):
		return
	case <-req.Context().Done():
		return
	}
	peer := r.sockets[1-s.side]
	defer peer.CloseNow()
	// Each handler pumps one direction. Backpressure bounds memory per socket.
	for {
		ctx, cancel := context.WithTimeout(req.Context(), 45*time.Second)
		kind, payload, err := c.Read(ctx)
		cancel()
		if err != nil || kind != websocket.MessageBinary || len(payload) == 0 {
			return
		}
		ctx, cancel = context.WithTimeout(req.Context(), 12*time.Second)
		size := max(len(payload), 64)
		err = h.admit(ctx, r, size)
		if err == nil {
			err = peer.Write(ctx, kind, payload)
		}
		cancel()
		if err != nil {
			return
		}
	}
}
func websocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
