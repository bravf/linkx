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
		network := &demandNetwork{l: &link{m: &manager{}}, refs: 1}
		if relay {
			network.path.Store("relay")
		} else {
			network.path.Store("direct")
		}
		c := p.wrap(framed{&demandConn{Conn: a, network: network}}, time.Now())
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
