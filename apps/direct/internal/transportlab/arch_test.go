//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/servicequic"
)

var bulk = 256 << 10

var payload = make([]byte, bulk)

type flow interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

func serveHTTP(c flow) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(21 * time.Second))
	br := bufio.NewReader(c)
	r, e := http.ReadRequest(br)
	if e != nil {
		return
	}
	r.Body.Close()
	n := 717
	if r.URL.Path == "/bulk" {
		n = bulk
	}
	if _, e = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", n); e != nil {
		return
	}
	for off := 0; off < n; off += 16384 {
		if _, e = c.Write(payload[off:min(off+16384, n)]); e != nil {
			return
		}
	}
}

type rack struct {
	start  time.Time
	client *side
	q      *servicequic.Session
	mux    *yamux.Session
}

func (r *rack) setup(ctx context.Context, sides [2]*side, mode string) (func(), error) {
	if mode == "D" {
		q, close, err := quicPair(ctx, sides)
		r.q = q
		return close, err
	}
	if mode == "B" {
		r.client = sides[1]
		go func() {
			for ctx.Err() == nil {
				raw, err := sides[0].pair.Connect(ctx)
				if err != nil {
					return
				}
				go func(c net.Conn) {
					conn := tls.Server(c, sides[0].cfg.Clone())
					if conn.HandshakeContext(ctx) != nil {
						c.Close()
						return
					}
					serveHTTP(conn)
				}(raw)
			}
		}()
		return func() {}, nil
	}
	if mode != "A" {
		return nil, fmt.Errorf("unknown policy %s", mode)
	}
	opts := yamux.DefaultConfig()
	opts.EnableKeepAlive = false
	opts.LogOutput = io.Discard
	opts.AcceptBacklog = 96
	opts.MaxStreamWindowSize = 1 << 20
	opts.ConnectionWriteTimeout = 6 * time.Second
	opts.StreamOpenTimeout = 15 * time.Second
	opts.StreamCloseTimeout = 10 * time.Second
	go func() {
		c, err := sides[0].tcp(ctx)
		if err != nil {
			return
		}
		defer c.Close()
		m, err := yamux.Server(c, opts)
		if err != nil {
			return
		}
		defer m.Close()
		for {
			s, e := m.Accept()
			if e != nil {
				return
			}
			go serveHTTP(s)
		}
	}()
	c, e := sides[1].tcp(ctx)
	if e != nil {
		return nil, e
	}
	m, e := yamux.Client(c, opts)
	if e != nil {
		c.Close()
		return nil, e
	}
	r.mux = m
	_, e = m.Ping()
	return func() { c.Close(); m.Close() }, e
}

type result struct {
	i                int
	ms, start, first int64
	n                int
	err              error
}

func (r *rack) get(ctx context.Context, i int, deadline time.Time) (o result) {
	start := time.Now()
	o.start = time.Since(r.start).Milliseconds()
	o.i = i

	defer func() { o.ms = time.Since(start).Milliseconds() }()
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var c flow
	if r.q != nil {
		st, err := r.q.OpenContext(ctx)
		if err != nil {
			o.err = err
			return
		}
		c = st
	} else if r.client != nil {
		c, o.err = r.client.tcp(ctx)
	} else {
		c, o.err = r.mux.Open()
	}
	if o.err != nil {
		return
	}
	defer c.Close()
	c.SetDeadline(deadline)
	path, n := "/small", 717
	if i < 4 {
		path, n = "/bulk", bulk
	}
	if _, o.err = fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: test.invalid\r\nConnection: close\r\n\r\n", path); o.err != nil {
		return
	}
	br := bufio.NewReader(c)
	if _, o.err = br.Peek(1); o.err != nil {
		return
	}
	o.first = time.Since(start).Milliseconds()
	resp, e := http.ReadResponse(br, nil)
	if e != nil {
		o.err = e
		return
	}
	if resp.ContentLength != int64(n) || resp.StatusCode != 200 {
		o.err = fmt.Errorf("bad header")
		return
	}
	data := make([]byte, n)
	o.n, o.err = io.ReadFull(resp.Body, data)
	if o.err == nil && !bytes.Equal(data, payload[:n]) {
		o.err = fmt.Errorf("bad data")
	}
	return
}
func run(t *testing.T, ctx context.Context, sides [2]*side, s *sim, loss int) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if os.Getenv("LONG_BULK") == "1" {
		bulk = 4 << 20
		payload = make([]byte, bulk)
	}
	rand.Read(payload)
	mode := os.Getenv("POLICY")
	r := &rack{}
	beg := time.Now()
	cleanup, err := r.setup(ctx, sides, mode)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	fmt.Println("PREP", time.Since(beg).Milliseconds())
	r.start = time.Now()
	idle := r.get(ctx, 20, time.Now().Add(3*time.Second))
	if idle.err != nil || s.tx.Load() == 0 {
		t.Fatalf("idle %v tx %d", idle.err, s.tx.Load())
	}
	time.Sleep(100 * time.Millisecond)
	r.start = time.Now()
	s.loss.Store(int64(loss))
	out := make(chan result, 16)
	deadline := r.start.Add(18 * time.Second)
	for i := range 16 {
		go func() {
			end := deadline
			if i >= 4 {
				time.Sleep(125*time.Millisecond + time.Duration(i-4)*250*time.Millisecond)
				end = minTime(end, time.Now().Add(6*time.Second))
			}
			out <- r.get(ctx, i, end)
		}()
	}
	var lat []int64
	var received, ok, quick int
	var last int64
	for range 16 {
		o := <-out
		fmt.Printf("GET i=%d start=%d first=%d ms=%d bytes=%d err=%v\n", o.i, o.start, o.first, o.ms, o.n, o.err)
		if o.i < 4 {
			received += o.n
			if o.err == nil {
				ok++
				last = max(last, o.start+o.ms)
			}
		} else if o.err == nil {
			lat = append(lat, o.ms)
			if o.ms <= 1000 {
				quick++
			}
		}
	}
	s.loss.Store(-1)
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p95 := int64(-1)
	if len(lat) > 0 {
		p95 = lat[(95*len(lat)-1)/100]
	}
	speed := float64(0)
	if ok == 4 {
		speed = float64(4*bulk*8) / float64(max(last, 1)) / 1000
	}
	fmt.Printf("RESULT policy=%s outer=%s fault=%d seed=%d idle=%d bulk=%d bytes=%d mbps=%.3f small=%d quick=%d p95=%d injected=%d eligible=%d fail=%d\n", mode, os.Getenv("OUTER"), loss, s.seed, idle.ms, ok, received, speed, len(lat), quick, p95, s.drop.Load(), s.large.Load(), s.fail.Load())
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
