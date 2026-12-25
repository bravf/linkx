package main

import (
	"bytes"
	"compress/flate"
	"context"
	"fmt"
	"github.com/hashicorp/yamux"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type captureFrame struct {
	channel
	data []byte
}

func (c *captureFrame) Write(b []byte) (int, error) { c.data = bytes.Clone(b); return len(b), nil }
func (c *captureFrame) Read(b []byte) (int, error)  { return copy(b, c.data), nil }

const getScript = "GET /test.js?v=ab HTTP/1.1\r\nHost: example.test\r\n"
const scriptHead = "HTTP/1.1 200 OK\r\nContent-Type: text/javascript\r\nCache-Control: max-age=31536000, immutable\r\n"

func TestAssetFrameIntegrity(t *testing.T) {
	wire := new(captureFrame)
	tx, rx := &atomic.Int64{}, &atomic.Int64{}
	s := &assetSender{channel: wire, saved: tx}
	r := assetReceiver{wire, rx}
	buf := make([]byte, 16384)
	for _, split := range []int{0, 1, 5, 22, 63, 111} {
		for _, piece := range []string{"G", "ET /test.js?v=ab HTTP/1.1\r\nHost: example.test\r\n\r", "\n"} {
			wire.data = append([]byte{1}, piece...)
			if _, err := s.Read(buf); err != nil {
				t.Fatal(err)
			}
		}
		body := strings.Repeat("let name = 'LinkX';\n", 1700)
		head := scriptHead + fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
		data := head + body
		before := tx.Load()
		for i := 0; i < len(data); {
			end := min(i+16383, len(data))
			if i == 0 && split > 0 {
				end = split
			}
			b := append([]byte{1}, data[i:end]...)
			if n, e := s.Write(b); e != nil || n != len(b) {
				t.Fatal(n, e)
			}
			n, e := r.Read(buf)
			if e != nil || !bytes.Equal(b, buf[:n]) {
				t.Fatal("mismatch", n, e, i, end)
			}
			i = end
		}
		if tx.Load()-before < 20000 || tx.Load() != rx.Load() {
			t.Fatal("accounting", tx.Load(), rx.Load())
		}
	}
	if n, e := s.Write([]byte{0}); n != 1 || e != nil || !bytes.Equal(wire.data, []byte{0}) {
		t.Fatal("FIN")
	}
}
func TestAssetBypass(t *testing.T) {
	for _, tc := range []struct{ request, head string }{
		{"POST /api HTTP/1.1\r\n", scriptHead}, {"GET /api HTTP/1.1\r\n", scriptHead},
		{getScript + "Authorization: Bearer sample\r\n", scriptHead}, {getScript + "Cookie: session=sample\r\n", scriptHead},
		{getScript + "Upgrade: websocket\r\n", scriptHead}, {getScript + "Range: bytes=0-\r\n", scriptHead},
		{getScript, scriptHead + "Set-Cookie: id=sample\r\n"}, {getScript, scriptHead + "Cache-Control: private\r\n"},
		{getScript, scriptHead + "Content-Encoding: gzip\r\n"}, {getScript, scriptHead + "Transfer-Encoding: chunked\r\n"},
		{getScript, scriptHead + "Vary: Cookie\r\n"}, {getScript, scriptHead + "Content-Length: 4096\r\n"},
		{getScript, scriptHead + "Cache-Control: no-transform\r\n"}, {getScript, strings.ReplaceAll(scriptHead, "text/javascript", "application/json")},
		{getScript, strings.ReplaceAll(scriptHead, "immutable", "no-cache")}, {getScript, strings.ReplaceAll(scriptHead, "200 OK", "403 Forbidden")},
		{getScript + strings.Repeat("a", 20000), scriptHead}, {"\x16\x03\x01", scriptHead}, {"SSH-2.0-test", scriptHead},
	} {
		o := new(assetObserver)
		o.request([]byte(tc.request + "\r\n"))
		packet := []byte(tc.head + "Content-Length: 4096\r\n\r\n" + strings.Repeat("a", 4096))
		if o.response(packet) != len(packet) {
			t.Fatalf("compressed %q %q", tc.request, tc.head)
		}
	}
	for _, size := range []int{300, 16383} {
		w := new(captureFrame)
		s := &assetSender{channel: w, saved: &atomic.Int64{}}
		s.observer.request([]byte(getScript + "\r\n"))
		s.observer.response([]byte(scriptHead + fmt.Sprintf("Content-Length: %d\r\n\r\n", size)))
		b := make([]byte, size+1)
		b[0] = 1
		if size > 1000 {
			for i := range b[1:] {
				b[i+1] = byte(rand.Uint32())
			}
		}
		s.Write(b)
		if !bytes.Equal(b, w.data) {
			t.Fatal("small or incompressible payload changed")
		}
	}
}
func TestBoundedAssetDecoder(t *testing.T) {
	compress := func(n int) []byte {
		b := bytes.NewBuffer([]byte{2, 0, 0})
		w, _ := flate.NewWriter(b, flate.BestSpeed)
		w.Write(make([]byte, n))
		w.Close()
		return b.Bytes()
	}
	good := compress(16383)
	for _, data := range [][]byte{{2}, {2, 255, 255, 1}, compress(16384), compress(1 << 20), good[:len(good)-1], append(bytes.Clone(good), 0)} {
		r := assetReceiver{&captureFrame{data: data}, &atomic.Int64{}}
		if _, err := r.Read(make([]byte, 16384)); err == nil {
			t.Fatal("bad frame accepted", len(data))
		}
	}
}
func TestRateSample(t *testing.T) {
	var s rateSample
	now := time.Now()
	s.sample(now, 100, 500)
	if a, b := s.sample(now.Add(2*time.Second), 300, 1500); a != 100 || b != 500 {
		t.Fatal(a, b)
	}
	if a, b := s.sample(now.Add(3*time.Second), 300, 1500); a != 0 || b != 0 {
		t.Fatal(a, b)
	}
	if a, b := s.sample(now.Add(12*time.Second), 999, 2000); a != 0 || b != 0 {
		t.Fatal("stale snapshot")
	}
}

// AcceptBacklog=1. The peer can still ping, but hasn't acknowledged the
// first stream and therefore the second SYN cannot proceed.
func TestHedgeBlockedOpen(t *testing.T) {
	x, y := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.AcceptBacklog = 1
	cfg.LogOutput = io.Discard
	a, err := yamux.Client(x, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := yamux.Server(y, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	c, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := a.Ping(); err != nil {
		t.Fatal(err)
	}
	p := &lanePool{}
	p.paths[0] = &directPath{mux: a}
	p.paths[1] = &directPath{mux: labMux(t, false)}
	p.paths[1].meter.add(1<<20, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	stream := p.open(ctx)
	if stream == nil {
		t.Fatal("no stream")
	}
	defer stream.Close()
	elapsed := time.Since(start)
	if stream.(*pathConn).path != p.paths[1] || elapsed >= 300*time.Millisecond || elapsed < 50*time.Millisecond {
		t.Fatal(elapsed)
	}
	t.Log("busy SYN queue avoided in", elapsed)
}
