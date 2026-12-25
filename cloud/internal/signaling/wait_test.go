package signaling

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSignalWakeAndCleanup(t *testing.T) {
	reg := NewRegistry()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	expiry := time.Now().Add(time.Minute).Truncate(time.Second)
	for _, kind := range []string{"offer", "answer", "cancel"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		lookupKind := kind
		if kind == "cancel" {
			reg.delete(id)
			lookupKind = "offer"
		}
		got := make(chan string, 1)
		go func() { v, _ := reg.lookup(ctx, id, lookupKind, true); got <- v }()
		for {
			reg.mu.Lock()
			n := reg.waiting
			reg.mu.Unlock()
			if n == 1 {
				break
			}
			if ctx.Err() != nil {
				cancel()
				t.Fatal("wait not registered")
			}
			time.Sleep(time.Millisecond)
		}
		expected := ""
		if kind == "cancel" {
			cancel()
		} else {
			expected = makeCode(id, kind, expiry)
			if kind == "offer" {
				reg.offer(id, expected, time.Now(), nil)
			} else {
				reg.setAnswer(id, expected, time.Now(), nil)
			}
		}
		select {
		case v := <-got:
			if v != expected {
				t.Error("bad wake", kind)
			}
		case <-time.After(time.Second):
			t.Error("delayed wake")
		}
		cancel()
		reg.mu.Lock()
		left := reg.waiting + len(reg.watch)
		reg.mu.Unlock()
		if left != 0 {
			t.Fatal("stale subscription")
		}
	}
}
func TestRelayBudgetAndLaneIsolation(t *testing.T) {
	t.Setenv("LINKX_RELAY_TOTAL_MIB", "")
	t.Setenv("LINKX_RELAY_PAIR_MIB", "")
	reg := NewRegistry()
	id := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	expiry := time.Now().Add(time.Minute).Truncate(time.Second)
	host, guest := http.Header{}, http.Header{}
	host.Set("LinkX-Lanes", "2")
	guest.Set("LinkX-Lanes", "2")
	reg.offer(id, makeCode(id, "offer", expiry), time.Now(), host)
	reg.setAnswer(id, makeCode(id, "answer", expiry), time.Now(), guest)
	if reg.hub.bandwidth.Limit() != 1<<20 || len(reg.hub.pending) != 6 {
		t.Fatal("wrong capacity")
	}
	tickets := func(h http.Header) []string {
		return append([]string{h.Get(ticketHeader)}, strings.Split(h.Get("LinkX-Data-Tickets"), ",")...)
	}
	a, b := tickets(host), tickets(guest)
	if len(a) != 3 || len(b) != 3 {
		t.Fatal("missing data tickets")
	}
	seen := map[*room]bool{}
	for i := range a {
		x, y := reg.hub.pending[a[i]], reg.hub.pending[b[i]]
		if x.room == nil || x.room != y.room || x.side == y.side || seen[x.room] || x.room.data != (i > 0) || x.room.budget != reg.hub.pending[a[0]].room.budget {
			t.Fatal("ticket isolation", i)
		}
		seen[x.room] = true
	}
}
