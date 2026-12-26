package main

import (
	"context"
	"encoding/json"
	"golang.org/x/time/rate"
	"linkx.local/direct/internal/easytier"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestLeaseRequiresSnapshotAndFreshResponse(t *testing.T) {
	m := &manager{loopback: true, links: map[string]*link{}}
	l := m.newLink(false, "", "peer")
	m.links["peer"] = l
	defer l.stop()
	now := time.Now()
	l.lastPong = now.Add(-31 * time.Second)
	l.online = true
	if !l.controlTick(now) || l.admitting(now) {
		t.Fatal("stale admission")
	}
	l.probeControl()
	probe := <-l.queue
	now = time.Now()
	reply := message{Kind: "pong", ID: probe.ID, Stamp: probe.Stamp}
	l.ackControl(reply, now)
	if l.admitting(now) {
		t.Fatal("pong without snapshot")
	}
	if err := l.receive(message{Kind: "services", ID: probe.ID}, false); err != nil {
		t.Fatal(err)
	}
	l.ackControl(reply, now.Add(11*time.Second))
	if l.admitting(now) {
		t.Fatal("old response")
	}
	l.ackControl(reply, now)
	if !l.admitting(now) {
		t.Fatal("fresh confirmation rejected")
	}
	ctx, cancel := context.WithCancel(l.ctx)
	l.grants["revoked"] = &grant{ctx: ctx, cancel: cancel}
	l.lastPong = now.Add(-30 * time.Second)
	l.syncGrants(grantSnapshot{})
	if ctx.Err() == nil {
		t.Fatal("local revocation delayed")
	}
	if l.controlTick(now.Add(time.Minute)) {
		t.Fatal("expired")
	}
}

func TestIndependentPathSegments(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	l := m.newLink(false, "", "peer")
	m.links["peer"] = l
	l.online = true
	defer l.stop()
	in, out := l.newDemand(true, "in"), l.newDemand(false, "out")
	in.refs = 1
	f := framed{&demandConn{network: in}}
	c := l.perf.wrap(f, time.Time{})
	defer track(f)()
	out.path.Store("direct")
	out.active.Add(1)
	for _, p := range []string{"relay", "direct", "", "relay"} {
		in.path.Store(p)
		c.count([]byte{1, 7, 8}, 3)
		l.perf.add(out, 3)
		d := l.localReport()
		if d.ActiveDirect+d.ActiveRelay+d.ActiveUnknown != 2 || (p == "" && d.ActiveUnknown != 1) {
			t.Fatal(d)
		}
	}
	r := l.perf.report()
	if r.Incoming != [3]uint64{2, 4, 2} || r.Outgoing != [3]uint64{12, 0, 0} || r.Direct != 14 || r.Unknown != 2 || r.Relay != 4 {
		t.Fatal(r)
	}
}

type packetProbe struct{ net.Conn }

func (s packetProbe) Send(b []byte, _ uint16) error           { _, err := s.Write(b); return err }
func (s packetProbe) Receive(b []byte, _ uint16) (int, error) { return s.Read(b) }
func (s packetProbe) Port() uint16                            { return 1 }
func TestLiveDatagramRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &manager{}
		l := m.newLink(false, "", "peer")
		defer l.stop()
		n := l.newDemand(false, "out")
		n.refs = 1
		a, b := net.Pipe()
		defer b.Close()
		x, y := net.Pipe()
		defer y.Close()
		u, v := net.Pipe()
		defer v.Close()
		w := &packetWire{channel: framed{&demandConn{Conn: u, network: n}}, sock: packetProbe{x}}
		go pumpPackets(l.ctx, a, w, l)
		var buf [32]byte
		for _, p := range []string{"relay", "direct", "", "relay"} {
			n.path.Store(p)
			if _, e := b.Write([]byte("udp")); e != nil {
				t.Fatal(e)
			}
			if got, e := y.Read(buf[:]); e != nil || got != 19 {
				t.Fatal(got, e)
			}
			synctest.Wait()
		}
		if r := l.perf.report(); r.Outgoing != [3]uint64{3, 6, 3} {
			t.Fatal(r)
		}
	})
}
func TestAdmissionBudgetsAndDrops(t *testing.T) {
	m := &manager{}
	for i := 0; i < 6; i++ {
		l := m.newLink(false, "", string(rune('a'+i)))
		defer l.stop()
		for j := 0; j < min(deviceFlows, machineFlows-i*deviceFlows); j++ {
			if !l.reserve() {
				t.Fatal(i, j)
			}
			defer l.releaseFlow()
		}
		if l.reserve() {
			t.Fatal("limit bypass")
		}
	}
	l := m.newLink(false, "", "other")
	defer l.stop()
	if l.reserve() {
		t.Fatal("machine limit bypass")
	}
	l.upload = rate.NewLimiter(1, 1500)
	if !l.upload.AllowN(time.Now(), 1500) || l.schedule(t.Context(), 1200, true) == nil {
		t.Fatal("expired datagram")
	}
}
func TestBoundedTrace(t *testing.T) {
	var tr nativeTrace
	for i := range 12 {
		n := []string{"Symmetric", "FullCone"}[i%2]
		tr.record(easytier.Diagnostics{TCP: n}, time.Duration(i)*time.Second)
	}
	if len(tr.History) != 8 || tr.History[0].MS != 4000 {
		t.Fatal(tr)
	}
	for i := range tr.Events {
		tr.Events[i] = [2]uint32{^uint32(0), ^uint32(0)}
	}
	d := pathReport{Stage: "relay", Inbound: &tr, Outbound: &tr}
	raw, err := json.Marshal(message{Kind: "ping", Report: &d})
	if err != nil || len(raw) > 8192 || !d.valid() {
		t.Fatal(len(raw), err)
	}
	tr.History[0].UDP = "192.0.2.1"
	if d.valid() || strings.Contains(string(raw), "192.0.2.1") {
		t.Fatal("unfiltered telemetry")
	}
}
func TestPressureAndFallback(t *testing.T) {
	now := time.Now()
	n := &demandNetwork{request: "r", directSince: now.Add(-12 * time.Second), idleSince: now}
	n.path.Store("direct")
	seed, cancel := context.WithCancel(t.Context())
	defer cancel()
	n.seedCancel = cancel
	n.pressure.Store(true)
	n.maintainSeed(now, 1)
	if n.parked {
		t.Fatal("unconfirmed")
	}
	n.observePeer("r", now)
	n.pressure.Store(true)
	if n.maintainSeed(now, 1) || !n.parked || seed.Err() == nil {
		t.Fatal("did not park")
	}
	n.path.Store("relay")
	n.pressure.Store(true)
	if n.maintainSeed(now, 1) || n.parked {
		t.Fatal("relay required")
	}
	n.pressure.Store(true)
	if !n.maintainSeed(now.Add(4*time.Second), 0) {
		t.Fatal("idle under pressure")
	}
}

func TestIdleDirectRetention(t *testing.T) {
	now := time.Now()
	for _, host := range []bool{false, true} {
		n := &demandNetwork{host: host, request: "r", directSince: now.Add(-time.Hour), idleSince: now.Add(-time.Hour)}
		n.path.Store("direct")
		seed, cancel := context.WithCancel(t.Context())
		n.seedCancel = cancel
		n.observePeer("r", now)
		if n.maintainSeed(now, 0) || n.parked || seed.Err() != nil {
			t.Fatal("healthy idle path was released without pressure")
		}
		later := now.Add(12 * time.Hour)
		n.observePeer("r", later)
		n.pressure.Store(true)
		if n.maintainSeed(later, 0) || !n.parked || seed.Err() == nil {
			t.Fatal("idle direct network should surrender only its bootstrap socket")
		}
		cancel()
		n.path.Store("relay")
		fallback := later.Add(3 * time.Second)
		if n.maintainSeed(fallback, 0) || n.parked || n.maintainSeed(fallback.Add(networkIdle-time.Millisecond), 0) {
			t.Fatal("direct idle time counted against fallback")
		}
		if n.maintainSeed(fallback.Add(24*time.Hour), 0) {
			t.Fatal("healthy relay expired")
		}
		n.pressure.Store(true)
		if n.maintainSeed(fallback.Add(24*time.Hour), 0) != !host {
			t.Fatal("only visitor should yield an idle relay under pressure")
		}
	}
}

func TestDirectRetentionRequiresFreshPeer(t *testing.T) {
	now := time.Now()
	for _, id := range []string{"r", "previous", ""} {
		n := &demandNetwork{request: "r", directSince: now.Add(-time.Hour), idleSince: now.Add(-time.Hour)}
		n.path.Store("direct")
		n.observePeer("r", now)
		if n.maintainSeed(now, 0) {
			t.Fatal("initial confirmation ignored")
		}
		n.parked = true
		n.observePeer(id, now)
		lost := now.Add(13 * time.Second)
		if id != "r" {
			lost = now
		}
		if n.maintainSeed(lost, 0) || n.parked || !n.maintainSeed(lost.Add(networkIdle), 0) {
			t.Fatal("stale or unrelated confirmation kept the network alive", id)
		}
	}
}

func TestIdleDirectCancellation(t *testing.T) {
	for _, action := range []string{"disconnect", "revoke", "stop receiving"} {
		t.Run(action, func(t *testing.T) {
			m := &manager{links: map[string]*link{}}
			m.cfg.Peers = []trust{{device: device{ID: "p"}}}
			l := m.newLink(false, "", "p")
			defer l.cancel()
			m.links["p"] = l
			l.online = true
			n := l.newDemand(action == "revoke", "r")
			n.path.Store("direct")
			now := time.Now()
			n.observePeer("r", now)
			if n.maintainSeed(now, 0) {
				t.Fatal("unexpected retirement")
			}
			switch action {
			case "disconnect":
				l.stop()
			case "revoke":
				ctx, cancel := context.WithCancel(l.ctx)
				defer cancel()
				l.grants["last"] = &grant{ctx: ctx, cancel: cancel}
				l.syncGrants(grantSnapshot{})
				if ctx.Err() == nil {
					t.Fatal("last grant still active")
				}
			case "stop receiving":
				m.cfg.Peers[0].NoAccess = true
				l.syncGrants(grantSnapshot{})
			}
			if n.ctx.Err() == nil || n.current() {
				t.Fatal("idle direct network survived explicit shutdown")
			}
		})
	}
}
