package main

import (
	"context"
	"github.com/hashicorp/yamux"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// A stream is pinned once a service label can have reached the peer. Only
// probes and unlabeled stream opens are raced. No application bytes are replayed on another path.
type traffic struct {
	direct, relay atomic.Int32
}
type pathConn struct {
	net.Conn
	path    *directPath
	relayed bool
}

func (l *link) track(relayed bool) func() {
	n := &l.traffic.direct
	if relayed {
		n = &l.traffic.relay
	}
	n.Add(1)
	return func() { n.Add(-1) }
}

// Account for busy writers and recent bytes, including traffic in the reverse
// direction. Penalize slow writes, decay the cost when a transfer finishes.
type loadMeter struct {
	writing  atomic.Int64
	mu       sync.Mutex
	last     time.Time
	bytes    int64
	pressure int64
}

func (m *loadMeter) decay(now time.Time) {
	if m.last.IsZero() {
		m.last = now
		return
	}
	units := now.Sub(m.last) / (250 * time.Millisecond)
	if units > 0 {
		m.bytes >>= units
		m.pressure >>= units
		m.last = m.last.Add(units * 250 * time.Millisecond)
	}
}
func (m *loadMeter) add(n int, delay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.decay(time.Now())
	m.bytes = min(m.bytes+int64(n), 8<<20)
	m.pressure = max(m.pressure, min(1000, delay.Milliseconds()))
}
func (m *loadMeter) score() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.decay(time.Now())
	return min(256, m.bytes/4096) + m.pressure + m.writing.Load()*24
}
func (c *pathConn) Write(p []byte) (int, error) {
	if c.path == nil {
		return c.Conn.Write(p)
	}
	m := &c.path.meter
	m.writing.Add(1)
	start := time.Now()
	n, e := c.Conn.Write(p)
	m.writing.Add(-1)
	m.add(n, time.Since(start))
	return n, e
}
func (c *pathConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	if c.path != nil && n > 2 {
		c.path.meter.add(n, 0)
		if c.path.hot {
			c.path.lastData.Store(time.Now().UnixMilli())
		}
	}
	return n, e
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

func (l *link) openService() (net.Conn, error) { return l.openFor(l.ctx) }
func (l *link) openFor(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if d := l.preferred.Load(); d != nil {
		if d.pool != nil {
			if c := d.pool.open(ctx); c != nil {
				return c, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if l.mux == nil || l.mux.IsClosed() || d.probe(ctx) {
			openCtx, end := context.WithTimeout(ctx, time.Duration(max(500, min(1500, d.latency.Load()*5)))*time.Millisecond)
			c, err := openMux(openCtx, d.mux)
			end()
			if err == nil {
				return &pathConn{c, d, false}, nil
			}
		} else if ctx.Err() == nil && d.suspect.CompareAndSwap(false, true) {
			l.pathStatus("暂用中继，正在复查直连", "直连未及时响应，已在发送请求前回退")
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if l.mux == nil || l.mux.IsClosed() {
		return nil, net.ErrClosed
	}
	if p := l.relayPool.Load(); p != nil {
		if c := p.open(ctx); c != nil {
			return c, nil
		}
	}
	c, err := openMux(ctx, l.mux)
	if err != nil {
		return nil, err
	}
	return &pathConn{c, nil, true}, nil
}

func onRelay(c channel) bool {
	if f, ok := c.(framed); ok {
		if pc, ok := f.Conn.(*pathConn); ok {
			return pc.relayed
		}
	}
	return false
}
