package fabric

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestCapacityWaitAndReuse(t *testing.T) {
	g := NewGateway(nil, func(ctx context.Context, name string) (string, func(), error) {
		return "127.0.0.1:12345", func() {}, nil
	})
	join := func(name string) *room {
		first, i := g.join(Login{ID: "A", Peer: "B", Network: name})
		second, j := g.join(Login{ID: "B", Peer: "A", Network: name})
		if first == nil || second != first || i == j {
			t.Fatal("admission")
		}
		return first
	}
	leave := func(name string, r *room) {
		q := Login{Network: name}
		g.leave(q, r, 0)
		g.leave(q, r, 1)
	}
	wait := func(r *room) {
		select {
		case <-r.ready:
		case <-time.After(2 * time.Second):
			t.Fatal("no recovery")
		}
	}
	for i := range cap(g.active) {
		name := fmt.Sprint(i)
		v := join(name)
		wait(v)
		if i > 0 {
			defer leave(name, v)
		}
	}
	v := join("reverse")
	select {
	case <-v.ready:
		t.Fatal("over capacity")
	case <-time.After(20 * time.Millisecond):
	}
	if g.waiting.Load() != 1 {
		t.Fatal("not queued")
	}
	lost := join("lost")
	leave("lost", lost)
	g.mu.Lock()
	first := g.rooms["0"]
	g.mu.Unlock()
	leave("0", first)
	wait(v)
	leave("reverse", v)
	next := join("next")
	wait(next)
	leave("next", next)
	if len(g.active) != 31 {
		t.Fatal("leak")
	}
}
