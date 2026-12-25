package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type writableAfterFin struct {
	net.Conn
	half chan struct{}
}

func (c writableAfterFin) CloseWrite() error { close(c.half); return nil }
func TestLongResponseAfterFIN(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		x, y := net.Pipe()
		defer y.Close()
		half := make(chan struct{})
		proxy := &bufferedTunnel{writableAfterFin{x, half}, bufio.NewReader(x)}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopped := make(chan struct{})
		go func() { defer close(stopped); bridge(ctx, framed{a}, proxy, &atomic.Int64{}, &atomic.Int64{}) }()
		f := framed{b}
		if _, e := f.Write([]byte{0}); e != nil {
			t.Fatal(e)
		}
		<-half
		for range 70 {
			time.Sleep(time.Second)
			if _, e := y.Write([]byte("reply")); e != nil {
				t.Fatal(e)
			}
			var resp [10]byte
			if n, err := f.Read(resp[:]); err != nil || string(resp[:n]) != "\x01reply" {
				t.Fatal(n, err)
			}
		}
		cancel()
		<-stopped
	})
}
func TestPathByteAttribution(t *testing.T) {
	p := new(performance)
	for _, relay := range []bool{true, false} {
		a, b := net.Pipe()
		c := p.wrap(framed{&pathConn{Conn: a, relayed: relay}}, time.Now())
		go func() {
			defer b.Close()
			f := framed{b}
			f.Write([]byte{1, 4, 5})
			f.Write([]byte{0})
			io.Copy(io.Discard, b)
		}()
		var buf [16]byte
		for range 2 {
			if _, err := c.Read(buf[:]); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.Write([]byte{2, 1, 2, 3}); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	r := p.report()
	if r.Direct != 5 || r.Relay != 5 || r.Compressed != 2 || r.First == 0 {
		t.Fatal(r)
	}
}
func TestAdaptiveLanesAndDrain(t *testing.T) {
	l := (&manager{}).newLink(true, "", "", "")
	defer l.cancel()
	l.adaptive = true
	now := time.Now()
	if l.desiredLanes(now) != 2 {
		t.Fatal("idle")
	}
	l.slots <- struct{}{}
	l.slots <- struct{}{}
	l.demand(now)
	if l.desiredLanes(now) != 6 || l.desiredLanes(now.Add(laneIdle)) != 2 {
		t.Fatal("incorrect lane demand")
	}
	pool := &lanePool{}
	d := &directPath{mux: labMux(t, false)}
	pool.paths[0] = d
	d.opening = 1
	if pool.drainLane(t.Context(), d) {
		t.Fatal("retired while opening")
	}
	d.opening = 0
	if !pool.drainLane(t.Context(), d) || pool.reserveExcept(nil) != nil {
		t.Fatal("draining path selectable")
	}
}
