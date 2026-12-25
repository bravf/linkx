package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/hashicorp/yamux"
	"io"
	"linkx.local/direct/internal/testnic"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func labMux(t *testing.T, stuck bool) *yamux.Session {
	a, b := net.Pipe()
	cl, err := yamux.Client(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stuck {
		go io.Copy(io.Discard, b)
	} else {
		srv, err := yamux.Server(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { srv.Close() })
		go func() {
			for {
				c, e := srv.Accept()
				if e != nil {
					return
				}
				go func() { defer c.Close(); io.Copy(io.Discard, c) }()
			}
		}()
	}
	t.Cleanup(func() { b.Close(); cl.Close() })
	return cl
}
func TestStalledLaneHedgesBeforeRelay(t *testing.T) {
	l := &link{m: &manager{}, ctx: context.Background(), mux: labMux(t, false)}
	main := &directPath{pool: &lanePool{}, mux: labMux(t, true)}
	for i := range main.pool.paths {
		main.pool.paths[i] = &directPath{mux: labMux(t, i == 0)}
	}
	l.preferred.Store(main)
	start := time.Now()
	c, e := l.openService()
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	elapsed := time.Since(start)
	if c.(*pathConn).relayed || elapsed > 350*time.Millisecond || l.mux.NumStreams() != 0 {
		t.Fatal("missed healthy lane", elapsed)
	}
	t.Logf("stalled lane and primary, direct selected in %v", elapsed)
}
func TestMeterAndCancelledProbe(t *testing.T) {
	p := &lanePool{}
	a, b := &directPath{mux: labMux(t, true)}, &directPath{mux: labMux(t, false)}
	p.paths[0], p.paths[1] = a, b
	a.meter.add(1<<20, 300*time.Millisecond)
	d := p.reserveExcept(nil)
	if d != b {
		t.Fatal("selected overloaded lane")
	}
	p.release(d)
	p.paths[1] = nil
	l := &link{m: &manager{}, ctx: context.Background(), mux: labMux(t, false), slots: make(chan struct{}, 1)}
	l.preferred.Store(&directPath{mux: b.mux, pool: p})
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	done := make(chan struct{})
	l.slots <- struct{}{}
	go func() { l.dial(ctx, service{ID: "review"}, netip.AddrPort{}, nil); close(done) }()
	for limit := time.Now().Add(time.Second); ; {
		a.probeMu.Lock()
		probing := a.flight != nil
		a.probeMu.Unlock()
		if probing {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("probe not started")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("slot retained")
	}
	if len(l.slots) > 0 || b.mux.NumStreams() != 0 || a.suspect.Load() {
		t.Fatal("cancel opened or poisoned a lane")
	}
	t.Log("slot released in", time.Since(start))
}

type timeoutFrame struct {
	framed
	failed chan error
}

func (a timeoutFrame) SetWriteDeadline(time.Time) error {
	return a.framed.SetWriteDeadline(time.Now().Add(80 * time.Millisecond))
}
func (a timeoutFrame) Write(p []byte) (int, error) {
	n, e := a.framed.Write(p)
	if e != nil {
		a.failed <- e
	}
	return n, e
}
func TestSlowConsumerReleasesBridge(t *testing.T) {
	a, b := net.Pipe()
	cl, _ := yamux.Client(a, nil)
	srv, _ := yamux.Server(b, nil)
	defer cl.Close()
	defer srv.Close()
	stream, e := cl.Open()
	if e != nil {
		t.Fatal(e)
	}
	r, e := srv.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	x, y := net.Pipe()
	defer y.Close()
	failed := make(chan error, 1)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		bridge(ctx, timeoutFrame{framed{stream}, failed}, x, &atomic.Int64{}, &atomic.Int64{})
		close(done)
	}()
	go y.Write(make([]byte, 600000))
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not stall")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bridge retained slot")
	}
	if _, err := cl.Ping(); err != nil {
		t.Fatal("sibling transport lost", err)
	}
}
func TestJournalClearsAndFlushes(t *testing.T) {
	m := &manager{path: filepath.Join(t.TempDir(), "state")}
	path := m.path + ".events"
	m.eventWriter = newJournal(path)
	for range 300 {
		m.log("a", "before")
	}
	if err := m.clearEvents(); err != nil {
		t.Fatal(err)
	}
	m.logs = nil
	for range 400 {
		m.log("a", "after")
	}
	m.eventWriter.close()
	b, e := os.ReadFile(path)
	var data []record
	if e != nil || json.Unmarshal(b, &data) != nil || len(data) != 200 || bytes.Contains(b, []byte("before")) {
		t.Fatal("journal order", e)
	}
}

// Real TCP stacks exchange delayed IPv4 packets. Loss is deterministic;
// retransmission is performed by TCP, never by LinkX replaying a request.
func TestImpairedTransport(t *testing.T) {
	if os.Getenv("LINKX_STRESS") != "1" {
		t.Skip("opt-in packet impairment suite")
	}
	delays, losses := []int{50, 100, 200}, []int{0, 1, 3, 5}
	if os.Getenv("LINKX_EXTENDED") == "1" {
		delays = append(delays, 20)
		losses = append(losses, 10)
	}
	for _, ms := range delays {
		for _, loss := range losses {
			t.Run(fmt.Sprintf("rtt%d-loss%d", ms, loss), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
				defer cancel()
				addr := netip.MustParseAddrPort("192.0.2.2:8000")
				_, a, e := testnic.New(netip.MustParseAddr("192.0.2.1"))
				if e != nil {
					t.Fatal(e)
				}
				_, b, e := testnic.New(addr.Addr())
				if e != nil {
					t.Fatal(e)
				}
				var workers sync.WaitGroup
				defer func() { cancel(); a.Close(); b.Close(); workers.Wait() }()
				var dropped, total atomic.Int64
				pipe := func(x, y *testnic.Net) {
					type pkt struct {
						at time.Time
						b  []byte
					}
					q := make(chan pkt, 1024)
					workers.Go(func() {
						sizes := []int{0}
						buf := [][]byte{make([]byte, 65536)}
						for i := 1; ; i++ {
							if _, e := x.Read(buf, sizes, 0); e != nil {
								return
							}
							total.Add(1)
							if i*loss/100 != (i-1)*loss/100 {
								dropped.Add(1)
								continue
							}
							select {
							case q <- pkt{time.Now().Add(time.Duration(ms) * time.Millisecond / 2), bytes.Clone(buf[0][:sizes[0]])}:
							case <-ctx.Done():
								return
							}
						}
					})
					workers.Go(func() {
						for {
							select {
							case <-ctx.Done():
								return
							case p := <-q:
								time.Sleep(time.Until(p.at))
								if ctx.Err() != nil {
									return
								}
								y.Write([][]byte{p.b}, 0)
							}
						}
					})
				}
				pipe(a, b)
				pipe(b, a)
				ln, e := b.ListenTCP(addr)
				if e != nil {
					t.Fatal(e)
				}
				defer ln.Close()
				client, e := a.DialContextTCPAddrPort(ctx, addr)
				if e != nil {
					t.Fatal(e)
				}
				defer client.Close()
				server, e := ln.Accept()
				if e != nil {
					t.Fatal(e)
				}
				defer server.Close()
				cl, _ := yamux.Client(client, nil)
				srv, _ := yamux.Server(server, nil)
				defer cl.Close()
				defer srv.Close()
				d := &directPath{mux: cl}
				d.latency.Store(int64(ms))
				pool := &lanePool{}
				pool.paths[0] = d
				in := pool.open(ctx)
				if in == nil {
					t.Fatal("no path")
				}
				defer in.Close()
				out, e := srv.AcceptStreamWithContext(ctx)
				if e != nil {
					t.Fatal(e)
				}
				defer out.Close()
				start := time.Now()
				want := bytes.Repeat([]byte("LinkX-A1"), 32768)
				x, y := net.Pipe()
				defer y.Close()
				z, w := net.Pipe()
				defer w.Close()
				go bridge(ctx, framed{in}, x, &atomic.Int64{}, &atomic.Int64{})
				go bridge(ctx, framed{out}, z, &atomic.Int64{}, &atomic.Int64{})
				go y.Write(want)
				w.SetReadDeadline(time.Now().Add(52 * time.Second))
				got := make([]byte, len(want))
				if _, e := io.ReadFull(w, got); e != nil || !bytes.Equal(got, want) {
					t.Fatal("transfer", e)
				}
				if loss > 0 && dropped.Load() == 0 {
					t.Fatal("no packet dropped")
				}
				t.Logf("256KiB verified in %v, dropped %d/%d", time.Since(start), dropped.Load(), total.Load())
			})
		}
	}
}

// Bulk and short transfers share a real pool. Compare every byte and check
// that every caller releases its stream. No external services are involved.
func TestMixedLoad(t *testing.T) {
	if os.Getenv("LINKX_STRESS") != "1" {
		t.Skip("opt-in mixed load")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := &lanePool{}
	data := bytes.Repeat([]byte("abcd-0123456789!"), 256)
	for i := range pool.paths {
		a, b := net.Pipe()
		opts := yamux.DefaultConfig()
		opts.MaxStreamWindowSize = 1 << 20
		opts.AcceptBacklog = 96
		cl, _ := yamux.Client(a, opts)
		srv, _ := yamux.Server(b, opts)
		defer cl.Close()
		defer srv.Close()
		pool.paths[i] = &directPath{mux: cl}
		go func() {
			for {
				c, err := srv.Accept()
				if err != nil {
					return
				}
				go func() {
					x, y := net.Pipe()
					go func() { defer y.Close(); io.Copy(y, y) }()
					bridge(ctx, framed{c}, x, &atomic.Int64{}, &atomic.Int64{})
				}()
			}
		}()
	}
	var bytesSent, bytesRead atomic.Int64
	get := func(n int) error {
		c := pool.open(ctx)
		if c == nil {
			return fmt.Errorf("open")
		}
		x, y := net.Pipe()
		defer y.Close()
		y.SetDeadline(time.Now().Add(60 * time.Second))
		go bridge(ctx, framed{c}, x, &bytesSent, &bytesRead)
		ch := make(chan error, 1)
		go func() {
			for range n {
				if _, e := y.Write(data); e != nil {
					ch <- e
					return
				}
			}
			ch <- nil
		}()
		buf := make([]byte, len(data))
		for range n {
			if _, e := io.ReadFull(y, buf); e != nil || !bytes.Equal(buf, data) {
				return fmt.Errorf("read mismatch: %v", e)
			}
		}
		return <-ch
	}
	start := time.Now()
	large := make(chan error, 1)
	go func() { large <- get(100 * 256) }()
	for bytesSent.Load() == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			for range 25 {
				if err := get(1); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	t.Log("1000 x 4KiB with 40 workers verified in", time.Since(start))
	if err := <-large; err != nil {
		t.Fatal(err)
	}
	t.Log("100MiB full duplex echo and short streams completed in", time.Since(start))
	for end := time.Now().Add(5 * time.Second); ; {
		remaining := 0
		for _, d := range pool.paths {
			remaining += d.mux.NumStreams()
		}
		if remaining == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("stale streams", remaining)
		}
		time.Sleep(20 * time.Millisecond)
	}
	want := int64((100 << 20) + 1000*4096)
	if bytesSent.Load() != want || bytesRead.Load() != want {
		t.Fatal("missing bytes", bytesSent.Load(), bytesRead.Load())
	}
}
