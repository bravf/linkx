package signaling

import (
	"crypto/rand"
	"net/http"
	"time"
)

const leaseHeader = "LinkX-Lane-Lease"

// Leases are separate from single-use upgrade tickets, bound to one side
// of a live primary session. Nothing is stored beyond the session lifetime.
func (h *relayHub) register(s slot, w http.ResponseWriter) func() {
	token := rand.Text()
	h.mu.Lock()
	h.leases[token] = s
	h.mu.Unlock()
	w.Header().Set(leaseHeader, token)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.leases, token)
		s.room.closed = true
		for _, r := range s.room.repair {
			if r != nil {
				for _, key := range r.tickets {
					delete(h.pending, key)
				}
			}
		}
	}
}
func (h *relayHub) renew(w http.ResponseWriter, req *http.Request, token string) {
	idx := req.Header.Get("LinkX-Lane")
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	s, ok := h.leases[token]
	if !ok || s.room.closed || (idx != "0" && idx != "1") || req.ContentLength != 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case <-s.room.ready:
	default:
		w.WriteHeader(http.StatusConflict)
		return
	}
	h.prune(now)
	i := int(idx[0] - '0')
	r := s.room.repair[i]
	if r == nil || r.closed {
		r = &room{budget: s.room.budget, data: true, ready: make(chan struct{}), parent: s.room}
		s.room.repair[i] = r
	}
	if r.claimed[s.side] || len(h.pending) >= 6*maxPairs {
		w.WriteHeader(http.StatusConflict)
		return
	}
	delete(h.pending, r.tickets[s.side])
	ticket := rand.Text()
	r.tickets[s.side] = ticket
	h.pending[ticket] = slot{r, s.side, now.Add(20 * time.Second)}
	w.Header().Set(ticketHeader, ticket)
	w.WriteHeader(http.StatusNoContent)
}
func (h *relayHub) expireRepair(r *room) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r.closed = true
	for _, ticket := range r.tickets {
		delete(h.pending, ticket)
	}
}

// Register original lanes too, so repairs cannot create additional live
// sockets or budgets alongside an existing lane.
func (h *relayHub) attach(primary, host, guest string, index int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pending[primary].room
	r := h.pending[host].room
	if p == nil || r == nil || guest == "" {
		return
	}
	r.parent = p
	r.tickets = [2]string{host, guest}
	p.repair[index] = r
}
