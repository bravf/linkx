package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/easytier"
)

type delayedPong struct {
	net.Conn
	delay atomic.Int64
}

func (d *delayedPong) Write(p []byte) (int, error) {
	time.Sleep(time.Duration(d.delay.Swap(0)))
	return d.Conn.Write(p)
}

// Keep an existing stream open across the original six-second deadline.
// Use real time because yamux pools timers across multiplexers.
func TestHeartbeatConfirmation(t *testing.T) {
	for _, delay := range []time.Duration{4 * time.Second, 7 * time.Second, 14 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			t.Parallel()
			x, y := net.Pipe()
			d := &delayedPong{Conn: y}
			cfg := yamux.DefaultConfig()
			cfg.EnableKeepAlive = false
			cfg.ConnectionWriteTimeout = 6 * time.Second
			cfg.LogOutput = io.Discard
			client, e := yamux.Client(x, cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer client.Close()
			server, e := yamux.Server(d, cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer server.Close()
			a, e := client.Open()
			if e != nil {
				t.Fatal(e)
			}
			b, e := server.Accept()
			if e != nil {
				t.Fatal(e)
			}
			check := func() {
				if _, e := b.Write([]byte{42}); e != nil {
					t.Fatal(e)
				}
				var buf [1]byte
				if _, e := io.ReadFull(a, buf[:]); e != nil || buf[0] != 42 {
					t.Fatal("existing stream failed", e)
				}
			}
			check()

			m := &manager{links: map[string]*link{}}
			l := m.newLink(false, "", "p")
			defer l.cancel()
			m.links["p"] = l
			l.online = true
			n := l.newDemand(false, "req")
			n.mux = client
			n.idleSince = time.Now()
			d.delay.Store(int64(delay))
			done := make(chan dropReason, 1)
			go func() { done <- n.monitor(nil, client) }()
			time.Sleep(16 * time.Second)

			if delay > 12*time.Second {
				select {
				case cause := <-done:
					if cause != "timeout" {
						t.Fatal(cause)
					}
				default:
					t.Fatal("stalled session was not detected")
				}
				return
			}
			select {
			case cause := <-done:
				t.Fatal("unexpected disconnect", cause)
			default:
			}
			if (l.perf.probeMiss.Load() == 1) != (delay > 6*time.Second) {
				t.Fatal("incorrect confirmation count")
			}
			check()
			n.cancel()
			<-done
		})
	}
}

func TestPrewarmRequiresCurrentRoute(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	m.cfg.Peers = []trust{{device: device{ID: "p"}}}
	l := m.newLink(false, "", "p")
	defer l.cancel()
	m.links["p"] = l
	l.online = true
	l.sessionKeys = &sessionKeys{}
	s := service{ID: "one", Generation: 3}
	l.remote = []service{s}
	n := &network{m: m, ready: true}
	m.network = n
	now := time.Now()
	m.logs = []record{{At: now.Unix(), Recent: recentTag(l.peerID, s.ID)}}
	n.prewarm(now)
	n.active = routeTable{{link: l, svc: s}}
	n.prewarm(now.Add(25 * time.Hour))
	m.cfg.Peers[0].NoAccess = true
	n.prewarm(now)
	m.cfg.Peers[0].NoAccess = false
	l.resync = "wait"
	n.prewarm(now)
	if l.outbound != nil || len(l.queue) != 0 {
		t.Fatal("unavailable route prewarmed")
	}
	l.resync = ""
	n.prewarm(now)
	if len(l.queue) != 1 || l.outbound == nil || !l.outbound.warm || l.outbound.refs != 0 {
		t.Fatal("missing warm network")
	}
	l.outbound.retire(false)
	n.prewarm(now)
	if l.outbound != nil {
		t.Fatal("looped after idle release")
	}
}

func TestRecoveryWaitRechecksGrant(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	m.cfg.Peers = []trust{{device: device{ID: "p"}}}
	l := m.newLink(false, "", "p")
	defer l.cancel()
	m.links["p"] = l
	l.online = true
	l.remote = []service{{ID: "s", Generation: 9}}
	old := l.newDemand(false, "old")
	old.startup = &easytier.Startup{PathMS: 1300}
	old.retire(false)
	n := l.newDemand(false, "new")
	n.established = true
	if l.localReport().Startup != nil {
		t.Fatal("stale startup milestone")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	exited := make(chan error, 1)
	go func() { _, err := l.openDemand(ctx, "s", 9); exited <- err }()
	for {
		m.mu.Lock()
		if n.refs > 0 {
			l.remote[0].Generation++
			close(n.ready)
			m.mu.Unlock()
			break
		}
		m.mu.Unlock()
		if ctx.Err() != nil {
			t.Fatal("no waiter")
		}
		time.Sleep(time.Millisecond)
	}
	if e := <-exited; e == nil || ctx.Err() != nil || n.refs != 0 || !n.current() {
		t.Fatal("stale grant or leaked reference", e)
	}
}

// Failure counters are local to the caller. A negative reply is different
// from losing the stream before the sharing device can reply.
func TestFailureBreakdown(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	m.cfg.Peers = []trust{{device: device{ID: "p"}}}
	l := m.newLink(false, "", "p")
	defer l.cancel()
	m.links["p"] = l
	l.online = true
	s := service{ID: "grant", Generation: 3, Port: 8088}
	l.remote = []service{s}
	x, y := net.Pipe()
	client, err := yamux.Client(x, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := yamux.Server(y, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	n := l.newDemand(false, "test")
	n.mux = client
	close(n.ready)
	for _, reply := range []int{0, -1, 1} {
		if !l.reserve() {
			t.Fatal("no capacity")
		}
		done := make(chan struct{})
		go func() { defer close(done); l.dial(t.Context(), s, netip.AddrPort{}, nil) }()
		c, e := server.Accept()
		if e != nil {
			t.Fatal(e)
		}
		f := framed{c}
		if _, e = f.Read(make([]byte, 352)); e != nil {
			t.Fatal(e)
		}
		if reply >= 0 {
			if _, e = f.Write([]byte{byte(reply)}); e != nil {
				t.Fatal(e)
			}
		}
		c.Close()
		<-done
	}
	s.Generation++
	if !l.reserve() {
		t.Fatal("no capacity")
	}
	l.dial(t.Context(), s, netip.AddrPort{}, nil)
	r := l.perf.report()
	if r.OpenCount != 4 || r.Failures != 3 || r.Unreachable != 1 || r.ResponseFailures != 1 || r.OpenFailures != 1 || r.LabelFailures != 0 || r.Busy != 0 || r.TargetErrors != 0 {
		t.Fatalf("wrong breakdown: %+v", r)
	}
}
