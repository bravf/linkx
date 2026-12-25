package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/servicequic"
)

// These sockets emulate the pair-scoped packet API, never bind off loopback.
type localDatagrams struct {
	unavailable bool
	drop        atomic.Bool
	open        atomic.Int32
}
type loopPacket struct {
	*net.UDPConn
	factory *localDatagrams
	once    sync.Once
}

func (f *localDatagrams) OpenPacket() (easytier.PacketSocket, error) {
	if f.unavailable {
		return nil, easytier.ErrUnavailable
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	f.open.Add(1)
	return &loopPacket{UDPConn: c, factory: f}, nil
}
func (p *loopPacket) Port() uint16 { return uint16(p.LocalAddr().(*net.UDPAddr).Port) }
func (p *loopPacket) Send(b []byte, port uint16) error {
	if p.factory.drop.Load() {
		return nil
	}
	_, err := p.WriteToUDP(b, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	return err
}
func (p *loopPacket) Receive(b []byte, port uint16) (int, error) {
	for {
		n, addr, err := p.ReadFromUDP(b)
		if err != nil {
			return 0, err
		}
		if int(port) == addr.Port {
			return n, nil
		}
	}
}
func (p *loopPacket) Close() error {
	p.once.Do(func() { p.UDPConn.Close(); p.factory.open.Add(-1) })
	return nil
}

type testBootstrap struct{ net.Conn }

func (p testBootstrap) Connect(context.Context) (net.Conn, error) { return p.Conn, nil }
func (p testBootstrap) Close()                                    { p.Conn.Close() }

func negotiatedPair(t *testing.T, mode string) (serviceSession, serviceSession) {
	t.Helper()
	return negotiatedOver(t, mode, nil, nil, &localDatagrams{})
}
func negotiatedOver(t *testing.T, mode string, realClient, realHost easytier.Pair, f *localDatagrams) (serviceSession, serviceSession) {
	t.Helper()
	cert := func() tls.Certificate {
		_, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		c, e := issuePeerCertificate(key, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	host, visitor := cert(), cert()
	if realClient == nil {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		client, err := net.Dial("tcp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		server, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		realClient, realHost = testBootstrap{client}, testBootstrap{server}
		t.Cleanup(func() { realClient.Close(); realHost.Close() })
	}
	f.unavailable = mode == "unavailable"
	f.drop.Store(mode == "drop")
	t.Cleanup(func() {
		if n := f.open.Load(); n != 0 {
			t.Errorf("leaked %d UDP endpoints", n)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type result struct {
		m      serviceSession
		reason string
	}
	left, right := make(chan message, 2), make(chan message, 2)
	run := func(isHost bool, pair easytier.Pair, local, remote tls.Certificate) result {
		m := &manager{links: map[string]*link{}}
		l := m.newLink(isHost, "", "test")
		t.Cleanup(l.cancel)
		l.sessionKeys = &sessionKeys{local: local, remote: remote.Leaf}
		n := l.newDemand(isHost, "request")
		n.useQUIC = mode != "old-host" && mode != "old-client"
		if pf, ok := pair.(easytier.PacketFactory); ok {
			n.packets = pf
		} else {
			n.packets = f
		}
		l.queue = left
		other := right
		if isHost {
			l.queue, other = right, left
		}
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case v := <-other:
					select {
					case n.offers <- *v.Offer:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		s, _, reason := n.authenticate(ctx, pair)
		if s != nil {
			t.Cleanup(func() { s.Close() })
		}
		return result{s, reason}
	}
	ch := make(chan result, 1)
	go func() { ch <- run(true, realHost, host, visitor) }()
	expected := host
	if mode == "mismatch" {
		expected = cert()
	}
	a := run(false, realClient, visitor, expected)
	b := <-ch
	if mode == "mismatch" {
		if a.m != nil || b.m != nil || f.open.Load() != 0 {
			t.Fatal("mismatched identity accepted")
		}
		return nil, nil
	}
	if a.m == nil || b.m == nil {
		t.Fatal("setup", a.reason, b.reason)
	}
	return a.m, b.m
}
func TestServiceNegotiation(t *testing.T) {
	for _, mode := range []string{"quic", "old-host", "old-client", "unavailable", "drop", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			a, b := negotiatedPair(t, mode)
			if mode == "mismatch" {
				return
			}
			for _, s := range []serviceSession{a, b} {
				_, ok := s.(*servicequic.Session)
				if ok != (mode == "quic") {
					t.Fatalf("unexpected session %T", s)
				}
			}
			var c net.Conn
			var err error
			if q, ok := a.(*servicequic.Session); ok {
				c, err = q.OpenContext(t.Context())
			} else {
				c, err = a.(*yamux.Session).Open()
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err = c.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
			s, err := b.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			s.SetReadDeadline(time.Now().Add(time.Second))
			var buf [5]byte
			if _, err = io.ReadFull(s, buf[:]); err != nil || string(buf[:]) != "hello" {
				t.Fatal(err, string(buf[:]))
			}
		})
	}
}
func TestQUICBlockedSibling(t *testing.T) {
	a, b := negotiatedPair(t, "quic")
	q := a.(*servicequic.Session)
	ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
	defer stop()
	stalled, err := q.OpenContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := stalled.Write(make([]byte, 8<<20)); done <- err }()
	first, err := b.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// Never drain the first stream. A second one must still make progress.
	second, err := q.OpenContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second.SetDeadline(time.Now().Add(2 * time.Second))
	data := bytes.Repeat([]byte("x"), 16384)
	if _, err = second.Write(data); err != nil {
		t.Fatal(err)
	}
	other, err := b.Accept()
	if err != nil {
		t.Fatal(err)
	}
	other.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len(data))
	if _, e := io.ReadFull(other, buf); e != nil || !bytes.Equal(data, buf) {
		t.Fatal("sibling blocked", e)
	}
	other.Close()
	second.Close()
	stalled.Close()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("unexpected full write")
		}
	case <-ctx.Done():
		t.Fatal("writer stuck after cancellation")
	}
	first.Close()
	if a.NumStreams() != 0 || b.NumStreams() != 0 || a.IsClosed() {
		t.Fatal("stream leak or session closed")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := q.OpenContext(canceled); !errors.Is(e, context.Canceled) {
		t.Errorf("canceled open: %v", e)
	}
}

func TestSocketOfferOrdering(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	l := m.newLink(false, "", "test")
	defer l.cancel()
	id, _ := randomID()
	other, _ := randomID()
	out := l.newDemand(false, id)
	in := l.newDemand(true, other)
	out.useQUIC = true
	in.useQUIC = true
	offer := message{Kind: "host-socket-v1", ID: id, Offer: &socketOffer{Step: 1, Value: 31000}}
	if l.demandMessage(offer) != nil || len(out.offers) != 1 || len(in.offers) != 0 {
		t.Fatal("wrong direction")
	}
	if l.demandMessage(offer) == nil {
		t.Fatal("duplicate step")
	}
	offer.Offer.Step = 3
	if l.demandMessage(offer) == nil {
		t.Fatal("skipped step")
	}
	offer.ID = other
	if l.demandMessage(offer) != nil || len(out.offers) != 1 || len(in.offers) != 0 {
		t.Fatal("stale request")
	}
	offer.Kind = "visitor-socket-v1"
	offer.Offer.Step = 1
	if l.demandMessage(offer) != nil || len(in.offers) != 1 {
		t.Fatal("reverse authorization")
	}
	in.retire(false)
	if l.demandMessage(offer) != nil || len(in.offers) != 1 {
		t.Fatal("retired offer")
	}
	d := pathReport{Stage: "direct", Outbound: &nativeTrace{Protocol: "quic"}}
	if !d.valid() {
		t.Fatal("valid transport report")
	}
	d.Outbound.Protocol = "unknown value"
	if d.valid() {
		t.Fatal("free-form protocol accepted")
	}
}

// The host sends its admission before starting a native endpoint. Stop at
// this boundary to inspect the real control messages without needing a seed.
type admissionProbe struct{}

func (admissionProbe) Start(context.Context, bool, string, string, easytier.Exchange) (easytier.Pair, error) {
	return nil, easytier.ErrUnavailable
}

func TestWakeCapability(t *testing.T) {
	for _, peer := range []string{"both-new", "old-visitor", "old-host"} {
		t.Run(peer, func(t *testing.T) {
			deviceID, _ := randomID()
			visitorID, _ := randomID()
			serviceID, _ := randomID()
			name, _ := randomID()
			server := &manager{links: map[string]*link{}, hostSlots: make(chan struct{}, 1), engine: admissionProbe{}}
			server.cfg.Self.ID = deviceID
			client := &manager{links: map[string]*link{}}
			client.cfg.Self.ID = visitorID
			a, b := client.newLink(false, "", deviceID), server.newLink(true, "", visitorID)
			defer a.cancel()
			defer b.cancel()
			client.links[deviceID] = a
			server.links[visitorID] = b
			a.online, b.online = true, true
			a.sessionKeys, b.sessionKeys = &sessionKeys{name: name}, &sessionKeys{name: name}
			b.grants[serviceID] = &grant{generation: 1, ctx: b.ctx, svc: service{ID: serviceID}}
			n, e := a.requestNetwork(serviceID, 1)
			if e != nil {
				t.Fatal(e)
			}
			w := <-a.queue
			if !w.QUIC || w.Kind != "wake-v1" {
				t.Fatal("capability not advertised")
			}
			if peer == "old-visitor" {
				w.QUIC = false
			}
			server.mu.Lock()
			e = b.receive(w, false)
			server.mu.Unlock()
			if e != nil {
				t.Fatal(e)
			}
			select {
			case admit := <-b.queue:
				if admit.Kind != "admit-v1" || admit.QUIC != w.QUIC {
					t.Fatalf("invalid capability response: %s %v", admit.Kind, admit.QUIC)
				}
				if peer == "old-host" {
					admit.QUIC = false
				}
				client.mu.Lock()
				e = a.receive(admit, false)
				use := n.useQUIC
				client.mu.Unlock()
				if e != nil || use != (peer == "both-new") {
					t.Fatalf("negotiated=%v err=%v", use, e)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no admission")
			}
		})
	}
}

// Use real quic-go timers. The short pause must not kill a stream. A
// persistent black hole must wake the session monitor without a TCP ping.
func TestQUICSilence(t *testing.T) {
	if testing.Short() {
		t.Skip("real network timers")
	}
	network := &localDatagrams{}
	a, b := negotiatedOver(t, "quic", nil, nil, network)
	m := &manager{links: map[string]*link{}}
	l := m.newLink(false, "", "peer")
	defer l.cancel()
	m.links["peer"] = l
	l.online = true
	n := l.newDemand(false, "silence")
	n.idleSince = time.Now()
	n.mux = a
	n.path.Store("direct")
	done := make(chan dropReason, 1)
	go func() { done <- n.monitor(nil, a) }()
	c, e := a.(*servicequic.Session).OpenContext(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Write([]byte{42}); e != nil {
		t.Fatal(e)
	}
	s, e := b.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var buf [1]byte
	read := func(want byte) {
		t.Helper()
		s.SetReadDeadline(time.Now().Add(14 * time.Second))
		if _, e := io.ReadFull(s, buf[:]); e != nil || buf[0] != want {
			t.Fatal("stream interrupted", e)
		}
	}
	read(42)
	network.drop.Store(true)
	if _, e = c.Write([]byte{43}); e != nil {
		t.Fatal(e)
	}
	time.Sleep(7 * time.Second)
	network.drop.Store(false)
	read(43)
	if a.IsClosed() || b.IsClosed() {
		t.Fatal("short outage retired active session")
	}
	t.Log("same stream delivered data after seven seconds without packets")
	start := time.Now()
	network.drop.Store(true)
	select {
	case cause := <-done:
		if cause != "closed" || !a.IsClosed() {
			t.Fatal("missing close notification", cause)
		}
		t.Log("monitor detected silent path loss after", time.Since(start))
	case <-time.After(32 * time.Second):
		t.Fatal("stale session still reported live")
	}
}
