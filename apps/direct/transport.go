package main

import (
	"context"
	"github.com/hashicorp/yamux"
	"net"

	"sync/atomic"
)

// A stream is pinned once a service label can have reached the peer. Only
// probes and unlabeled stream opens are raced. No application bytes are replayed on another path.
type traffic struct {
	direct, relay atomic.Int32
}

func (l *link) track(relayed bool) func() {
	n := &l.traffic.direct
	if relayed {
		n = &l.traffic.relay
	}
	n.Add(1)
	return func() { n.Add(-1) }
}

// Open may block on a mux write or a full SYN queue. The worker owns any
// late result until the unbuffered hand-off; cancellation never leaks a stream.
func openMux(ctx context.Context, s *yamux.Session) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result)
	go func() {
		c, err := s.Open()
		select {
		case ch <- result{c, err}:
		case <-ctx.Done():
			if c != nil {
				c.Close()
			}
		}
	}()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func onRelay(c channel) bool {
	if n := networkOf(c); n != nil {
		return n.route() == "relay"
	}
	return false
}
