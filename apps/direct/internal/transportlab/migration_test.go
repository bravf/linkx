//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	et "linkx.local/direct/internal/easytier"
)

// The optional direct candidate is an isolated TCP loopback bridge. EasyTier
// still decides the route. Only the bridge is removed, never the QUIC session.
func TestRouteMigration(t *testing.T) {
	path, sha := os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA")
	if path == "" {
		t.Skip("requires native library")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	code := make([]byte, 24)
	_, err := rand.Read(code)
	check(err)
	sides := [2]*side{{host: true, code: code}, {code: code}}
	name, key := sides[0].token("net"), sides[0].token("secret")
	seed, seedPort, err := et.Seed(ctx, path, sha, name, key)
	check(err)
	defer seed.Close()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(err)
	defer ln.Close()
	h, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(err)
	addr := h.Addr().(*net.TCPAddr)
	h.Close()
	var enabled atomic.Bool
	direct, cut := context.WithCancel(ctx)
	defer cut()
	go func() {
		for {
			a, e := ln.AcceptTCP()
			if e != nil {
				return
			}
			if !enabled.Load() {
				a.Close()
				continue
			}
			b, e := net.DialTCP("tcp4", nil, addr)
			if e != nil {
				a.Close()
				continue
			}
			closeBoth := func() { a.Close(); b.Close() }
			stop := context.AfterFunc(direct, closeBoth)
			go func() { defer closeBoth(); defer stop(); io.Copy(a, b) }()
			go func() { defer closeBoth(); io.Copy(b, a) }()
		}
	}()
	for i, s := range sides {
		s.pair, err = et.Leaf(ctx, s.host, name, key, seedPort, uint16([]int{addr.Port, ln.Addr().(*net.TCPAddr).Port}[i]))
		check(err)
		defer s.pair.Close()
		check(s.setupTLS())
	}
	wait := func(want string) {
		t.Helper()
		start := time.Now()
		for time.Since(start) < 25*time.Second && ctx.Err() == nil {
			if et.Route(sides[0].pair) == want && et.Route(sides[1].pair) == want {
				t.Logf("both %s after %v", want, time.Since(start))
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("want %s got %s / %s", want, et.Route(sides[0].pair), et.Route(sides[1].pair))
	}
	wait("relay")
	q, closePair, err := quicPair(ctx, sides)
	check(err)
	defer closePair()
	r := &rack{start: time.Now(), q: q}
	// Transfer a single HTTP request in parts across both route changes.
	held, err := q.OpenContext(ctx)
	check(err)
	defer held.Close()
	check(held.SetDeadline(time.Now().Add(60 * time.Second)))
	_, err = fmt.Fprint(held, "GET /small HTTP/1.1\r\n")
	check(err)
	probe := func() {
		t.Helper()
		o := r.get(ctx, 4, time.Now().Add(8*time.Second))
		if o.err != nil || o.n != 717 {
			t.Fatalf("fresh stream after switch: %+v", o)
		}
		t.Logf("same session, HTTP 200 in %dms", o.ms)
	}
	probe()
	enabled.Store(true)
	wait("direct")
	probe()
	_, err = fmt.Fprint(held, "Host: test.invalid\r\n")
	check(err)
	enabled.Store(false)
	cut()
	wait("relay")
	probe()
	_, err = fmt.Fprint(held, "\r\n")
	check(err)
	data, err := io.ReadAll(held)
	check(err)
	if !bytes.HasPrefix(data, []byte("HTTP/1.1 200 OK")) || !bytes.HasSuffix(data, payload[:717]) {
		t.Fatal("long stream lost")
	}
}
