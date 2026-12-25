package main

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/easytier"
)

// A pool belongs to one authenticated pair, never to an IP or a service.
// The primary session remains available for control and compatibility.
type lanePool struct {
	repair    bool
	relay     bool
	connector easytier.LaneConnector
	once      sync.Once
	announced sync.Once
	workers   sync.WaitGroup
	mu        sync.Mutex
	paths     [easytier.DataLanes]*directPath
	next      int
}

func (p *lanePool) start(ctx context.Context, l *link, u *upgrade) {
	p.once.Do(func() {
		for i := range p.paths {
			p.workers.Go(func() {
				backoff := time.Second
				for ctx.Err() == nil && l.waitDemand(ctx, i) {
					raw, err := p.connector.ConnectLane(ctx, i)
					if err == nil {
						if p.serveLane(ctx, l, u, i, raw) {
							backoff = time.Second
						}
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(jitter(backoff)):
					}
					backoff = min(15*time.Second, backoff*2)
				}
			})
		}
	})
}

func (p *lanePool) serveLane(ctx context.Context, l *link, u *upgrade, index int, raw net.Conn) bool {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	l.m.mu.Lock()
	cfg := peerTLS(u.local, u.remote)
	l.m.mu.Unlock()
	protocol := "linkx-parallel-v1"
	if p.relay {
		protocol = "linkx-relay-data-v1"
	}
	cfg.NextProtos = []string{protocol}
	var c *tls.Conn
	if l.host {
		c = tls.Server(raw, cfg)
	} else {
		c = tls.Client(raw, cfg)
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	err := c.HandshakeContext(deadline)
	cancel()
	if err != nil || c.ConnectionState().NegotiatedProtocol != protocol {
		return false
	}
	opts := yamux.DefaultConfig()
	opts.EnableKeepAlive = false
	opts.MaxStreamWindowSize = 1024 * 1024
	opts.LogOutput = io.Discard
	opts.ConnectionWriteTimeout = 12 * time.Second
	opts.StreamOpenTimeout = 10 * time.Second
	opts.StreamCloseTimeout = 10 * time.Second
	opts.AcceptBacklog = 96
	var mux *yamux.Session
	if l.host {
		mux, err = yamux.Server(c, opts)
	} else {
		mux, err = yamux.Client(c, opts)
	}
	if err != nil {
		return false
	}
	defer mux.Close()
	d := &directPath{mux: mux, hot: true}
	ping := func() bool {
		rtt, err := mux.Ping()
		if err != nil {
			return false
		}
		d.latency.Store(max(1, rtt.Milliseconds()))
		d.suspect.Store(false)
		return true
	}
	if !ping() || ctx.Err() != nil {
		return false
	}
	go l.acceptOn(mux, d, p.relay)
	p.mu.Lock()
	p.paths[index] = d
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.paths[index] = nil; p.mu.Unlock() }()
	if !p.relay && p.count() == len(p.paths) {
		p.announced.Do(func() { l.event("并行数据通道已全部就绪") })
	}
	// Congestion on one data connection cannot tear down sibling streams.
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-mux.CloseChan():
			return true
		case now := <-tick.C:
			if ((!p.relay && !l.want(index, now)) || (p.repair && l.parkRelay(index))) && p.drainLane(ctx, d) {
				return true
			}
			if !ping() {
				return true
			}
		}
	}
}

// Reserve before probing so simultaneous opens spread over distinct lanes.
func (p *lanePool) reserveExcept(tried map[*directPath]bool) *directPath {
	p.mu.Lock()
	defer p.mu.Unlock()
	index, best := -1, int64(1<<62)
	for offset := range p.paths {
		i := (p.next + offset) % len(p.paths)
		d := p.paths[i]
		if d == nil || d.draining.Load() || tried[d] || d.mux.IsClosed() || d.suspect.Load() {
			continue
		}
		cost := int64(d.opening+d.mux.NumStreams())*100 + min(90, d.latency.Load()/2) + d.meter.score()
		if cost < best {
			index, best = i, cost
		}
	}
	if index < 0 {
		return nil
	}
	p.next = (index + 1) % len(p.paths)
	d := p.paths[index]
	d.opening++
	return d
}
func (p *lanePool) release(d *directPath) { p.mu.Lock(); d.opening--; p.mu.Unlock() }

// A responsive ping does not imply that the mux has space for a SYN.
// Hedge the open as well as the probe. Only the returned stream can receive
// a service label. Close late streams without sending any application data.
func (p *lanePool) open(ctx context.Context) net.Conn {
	tried := make(map[*directPath]bool)
	first := p.reserveExcept(tried)
	if first == nil {
		return nil
	}
	race, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan net.Conn)
	pending := 0
	launch := func(d *directPath) {
		tried[d] = true
		pending++
		go func() {
			var stream net.Conn
			if d.probe(race) && race.Err() == nil {
				op, end := context.WithTimeout(race, time.Duration(max(350, min(1500, d.latency.Load()*5)))*time.Millisecond)
				c, err := openMux(op, d.mux)
				end()
				if err == nil {
					stream = &pathConn{c, d, p.relay}
				}
			}
			if stream == nil && race.Err() == nil {
				d.suspect.Store(true)
			}
			p.release(d)
			select {
			case ready <- stream:
			case <-race.Done():
				if stream != nil {
					stream.Close()
				}
			}
		}()
	}
	launch(first)
	delay := time.Duration(max(60, min(240, first.latency.Load()*2+20))) * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for pending > 0 {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			first.meter.add(0, 500*time.Millisecond)
			if next := p.reserveExcept(tried); next != nil {
				launch(next)
				timer.Reset(delay)
			}
		case c := <-ready:
			pending--
			if c != nil {
				if ctx.Err() != nil {
					c.Close()
					return nil
				}
				return c
			}
			if next := p.reserveExcept(tried); next != nil {
				launch(next)
			}
		}
	}
	return nil
}

func (p *lanePool) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, d := range p.paths {
		if d != nil && !d.draining.Load() && !d.suspect.Load() && !d.mux.IsClosed() {
			n++
		}
	}
	return n
}
