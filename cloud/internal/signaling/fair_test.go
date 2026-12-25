package signaling

import (
	"context"
	"golang.org/x/time/rate"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFairTurns(t *testing.T) {
	a, b := rate.NewLimiter(100, 100), rate.NewLimiter(100, 100)
	q := new(fairQueue)
	for range 4 {
		q.enqueue(a, &transfer{remaining: 32768})
	}
	q.enqueue(b, &transfer{remaining: 32768})
	for i := range 8 {
		k, r := q.pop()
		if (k == a) != (i%2 == 0) {
			t.Fatal("parallel sockets took another pair's turn", i)
		}
		q.enqueue(k, r)
	}
	short := &transfer{remaining: 128, primary: true}
	q.enqueue(b, short)
	if _, r := q.pop(); r != short {
		t.Fatal("delayed primary")
	}
	q.enqueue(b, short)
	if _, r := q.pop(); r == short {
		t.Fatal("priority starved data")
	}
}
func TestCancelledBudget(t *testing.T) {
	hub := newHub()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if hub.admit(ctx, &room{budget: hub.pairBudget()}, 1024) == nil {
		t.Fatal("cancelled wait admitted")
	}
}
func TestRenewalScope(t *testing.T) {
	h := newHub()
	guest := h.match("host", time.Now())
	primary := h.pending[guest]
	w := httptest.NewRecorder()
	revoke := h.register(primary, w)
	lease := w.Header().Get(leaseHeader)
	renew := func(token, idx string, status int) string {
		r := httptest.NewRequest("POST", apiPrefix+"/relay", nil)
		r.Header.Set("LinkX-Lane", idx)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("unexpected response %d", w.Code)
		}
		return w.Header().Get(ticketHeader)
	}
	renew(lease, "0", http.StatusConflict)
	close(primary.room.ready)
	renew("host", "0", http.StatusForbidden)
	renew(lease, "2", http.StatusForbidden)
	old := renew(lease, "1", 204)
	ticket := renew(lease, "1", 204)
	s := h.pending[ticket]
	if s.room == nil || s.side != primary.side || s.room.budget != primary.room.budget || !s.room.data || ticket == old || h.pending[old].room != nil {
		t.Fatal("wrong scope")
	}
	s.room.claimed[primary.side] = true
	renew(lease, "1", http.StatusConflict)
	revoke()
	if h.pending[ticket].room != nil {
		t.Fatal("pending ticket outlived session")
	}
	renew(lease, "0", http.StatusForbidden)
}
