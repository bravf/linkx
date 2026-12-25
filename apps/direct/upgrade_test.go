package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"linkx.local/direct/internal/easytier"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/pion/webrtc/v4"
)

type delayedFactory struct {
	ready chan struct{}
	inner easytier.Factory
}

func (d *delayedFactory) Start(ctx context.Context, host bool, n, key string, x easytier.Exchange) (easytier.Pair, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-d.ready:
		return d.inner.Start(ctx, host, n, key, x)
	}
}

type dropWrites struct {
	net.Conn
	drop atomic.Bool
}

func (c *dropWrites) Write(b []byte) (int, error) {
	if c.drop.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}
func TestUpgradeAndFallback(t *testing.T) {
	newPeer := func(host bool, id string) *link {
		m := &manager{path: filepath.Join(t.TempDir(), "state")}
		l := m.newLink(host, "", "", id)
		m.links = map[string]*link{id: l}
		l.online = true
		l.status = "online"
		t.Cleanup(l.cancel)
		return l
	}
	a, b := newPeer(true, "B"), newPeer(false, "A")
	x, y := net.Pipe()
	var err error
	a.mux, err = yamux.Server(x, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.mux, err = yamux.Client(y, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.mux.Close()
	defer b.mux.Close()
	old, err := b.openService()
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	oldPeer, err := a.mux.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer oldPeer.Close()
	cert := func() (tls.Certificate, *x509.Certificate) {
		s := webrtc.SessionDescription{SDP: "v=0\r\nm=application 1 UDP/DTLS/SCTP webrtc-datachannel\r\n"}
		c, e := advertiseRelay(&s)
		if e != nil {
			t.Fatal(e)
		}
		return c, relayCert(s.SDP)
	}
	ca, pa := cert()
	cb, pb := cert()
	ua, ub := &upgrade{local: ca, remote: pb}, &upgrade{local: cb, remote: pa}
	// A buffered TCP socket permits TLS 1.3 to exchange simultaneous records.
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
	defer client.Close()
	defer server.Close()
	loss := &dropWrites{Conn: client}
	var workers sync.WaitGroup
	workers.Go(func() { a.authenticatePath(server, ua, nil, a.ctx) })
	workers.Go(func() { b.authenticatePath(loss, ub, nil, b.ctx) })
	defer func() { a.cancel(); b.cancel(); workers.Wait() }()
	wait := func(direct bool) {
		t.Helper()
		for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
			if (a.preferred.Load() != nil) == direct && (b.preferred.Load() != nil) == direct {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("path never became direct=%t", direct)
	}
	wait(true)
	// A previously opened relay stream must still work after the transition.
	old.SetDeadline(time.Now().Add(time.Second))
	oldPeer.SetDeadline(time.Now().Add(time.Second))
	if _, err := old.Write([]byte("keep")); err != nil {
		t.Fatal(err)
	}
	var buf [4]byte
	if _, err := io.ReadFull(oldPeer, buf[:]); err != nil || string(buf[:]) != "keep" {
		t.Fatal("relay interrupted", err)
	}
	fresh, err := b.openService()
	if err != nil {
		t.Fatal(err)
	}
	f := framed{fresh}
	f.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := f.Write([]byte(streamPrefix + strings.Repeat("a", 32))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(buf[:]); err == nil || isTimeout(err) {
		t.Fatal("ungranted request was not rejected", err)
	}
	f.Close()
	// Simulate a silent upstream outage, without a FIN or RST.
	loss.drop.Store(true)
	start := time.Now()
	first, err := b.openService()
	if err != nil {
		t.Fatal(err)
	}
	ctxProbe, stopProbe := context.WithTimeout(context.Background(), time.Second)
	accepted, err := a.mux.AcceptStreamWithContext(ctxProbe)
	stopProbe()
	if err != nil || time.Since(start) > 2*time.Second {
		t.Fatal("first request did not reach relay", err)
	}
	first.Close()
	accepted.Close()
	t.Log("silent drop: first new stream admitted on relay in", time.Since(start))
	loss.drop.Store(false)
	server.Close()
	wait(false)
	fallback, err := b.openService()
	if err != nil {
		t.Fatal(err)
	}
	defer fallback.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	other, err := a.mux.AcceptStreamWithContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
}
func isTimeout(err error) bool { v, ok := err.(net.Error); return ok && v.Timeout() }

func TestPathRenewal(t *testing.T) {
	issue := func() tls.Certificate {
		c, err := advertiseRelay(&webrtc.SessionDescription{})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	original, other := issue(), issue()
	a := &link{online: true, upgrade: &upgrade{local: original}, queue: make(chan message, 1)}
	b := &link{online: true, upgrade: &upgrade{remote: original.Leaf}}
	later := time.Now().Add(51 * time.Minute)
	a.renewPathCertificate(later)
	select {
	case msg := <-a.queue:
		if err := b.receive(msg, false); err == nil {
			t.Fatal("future certificate accepted")
		}
		if err := b.acceptPathCertificate(msg.Key, later); err != nil {
			t.Fatal(err)
		}
		if !b.upgrade.remote.Equal(a.upgrade.local.Leaf) {
			t.Fatal("new certificate not pinned")
		}
		if b.acceptPathCertificate(msg.Key, later) == nil {
			t.Fatal("replayed renewal")
		}
		b.upgrade.remote = other.Leaf
		if b.acceptPathCertificate(msg.Key, later) == nil {
			t.Fatal("incorrect key")
		}
	default:
		t.Fatal("missing renewal")
	}
}

func TestConcurrentChecksShareOnlyPendingProbe(t *testing.T) {
	x, y := net.Pipe()
	defer x.Close()
	defer y.Close()
	client, err := yamux.Client(x, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	d := &directPath{mux: client}
	// Hold the reply until every concurrent caller has joined the same check.
	first := d.pendingProbe()
	var callers sync.WaitGroup
	for range 32 {
		callers.Go(func() {
			if d.pendingProbe() != first {
				t.Error("duplicate in-flight ping")
			}
		})
	}
	callers.Wait()
	server, err := yamux.Server(y, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	select {
	case <-first.done:
		if !first.ok {
			t.Fatal("unsuccessful ping")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe stalled")
	}
	next := d.pendingProbe()
	if next == first {
		t.Fatal("stale success reused")
	}
	select {
	case <-next.done:
		if !next.ok {
			t.Fatal("second ping failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second probe stalled")
	}
}

func TestEarlyParallelStart(t *testing.T) {
	if iceWindow(true, true) >= 2*time.Second || iceWindow(false, true) >= 2*time.Second || iceWindow(false, true) <= iceWindow(true, true) {
		t.Fatal("initial wait")
	}
	for _, host := range []bool{true, false} {
		if iceWindow(host, false) != 35*time.Second {
			t.Fatal("no relay")
		}
	}
}
