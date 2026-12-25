package main

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// Emulate loss recovery on the connection carrying a large JS bundle.
// The timer is a controlled delay, not a measurement of Internet speed.
type delayedBundle struct {
	net.Conn
	once    sync.Once
	blocked chan struct{}
}

func (b *delayedBundle) Write(p []byte) (int, error) {
	if len(p) >= 16384 {
		b.once.Do(func() { close(b.blocked); time.Sleep(450 * time.Millisecond) })
	}
	return b.Conn.Write(p)
}

func TestBundleAndSmallModules(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "parallel"}[parallel], func(t *testing.T) {
			blocked := make(chan struct{})
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			makeSession := func(delay bool) *directPath {
				a, b := net.Pipe()
				if delay {
					a = &delayedBundle{Conn: a, blocked: blocked}
				}
				opts := yamux.DefaultConfig()
				opts.EnableKeepAlive = false
				opts.LogOutput = io.Discard
				server, e := yamux.Server(a, opts)
				if e != nil {
					t.Fatal(e)
				}
				client, e := yamux.Client(b, opts)
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { client.Close(); server.Close() })
				go func() {
					for {
						c, e := server.Accept()
						if e != nil {
							return
						}
						go func() {
							defer c.Close()
							var tag [1]byte
							if _, e := io.ReadFull(c, tag[:]); e != nil {
								return
							}
							size := 4096
							if tag[0] == 1 {
								size = 265000
							}
							_, _ = c.Write(make([]byte, size))
						}()
					}
				}()
				return &directPath{mux: client}
			}
			main := makeSession(!parallel)
			l := &link{ctx: ctx}
			l.preferred.Store(main)
			if parallel {
				main.pool = &lanePool{}
				for i := range main.pool.paths {
					main.pool.paths[i] = makeSession(i == 0)
				}
			}
			get := func(big bool) error {
				c, e := l.openService()
				if e != nil {
					return e
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(3 * time.Second))
				size := 4096
				tag := byte(0)
				if big {
					size = 265000
					tag = 1
				}
				if _, e = c.Write([]byte{tag}); e != nil {
					return e
				}
				_, e = io.CopyN(io.Discard, c, int64(size))
				return e
			}
			done := make(chan error, 1)
			go func() { done <- get(true) }()
			select {
			case <-blocked:
			case <-ctx.Done():
				t.Fatal("bundle did not start")
			}
			start := time.Now()
			small := make(chan error, 5)
			for range 5 {
				go func() { small <- get(false) }()
			}
			if _, err := main.mux.Ping(); err != nil {
				t.Fatal(err)
			}
			ping := time.Since(start)
			for range 5 {
				if err := <-small; err != nil {
					t.Fatal(err)
				}
			}
			elapsed := time.Since(start)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			t.Logf("265 kB bundle with injected 450ms stall: ping=%v, five 4 KiB modules=%v", ping, elapsed)
			if parallel && elapsed >= 350*time.Millisecond {
				t.Fatal("small requests blocked behind bundle")
			}
			if !parallel && elapsed < 350*time.Millisecond {
				t.Fatal("fixture missed head-of-line blocking")
			}
		})
	}
}

func TestDelayedLabelDoesNotBlockOtherStreams(t *testing.T) {
	a, b := net.Pipe()
	server, e := yamux.Server(a, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	client, e := yamux.Client(b, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	l := &link{}
	go l.acceptServices(server)
	first, e := client.Open()
	if e != nil {
		t.Fatal(e)
	}
	defer first.Close()
	second, e := client.Open()
	if e != nil {
		t.Fatal(e)
	}
	defer second.Close()
	second.SetDeadline(time.Now().Add(time.Second))
	if _, e = (framed{second}).Write([]byte("not-a-service")); e != nil {
		t.Fatal(e)
	}
	if _, e = second.Read(make([]byte, 1)); e == nil || isTimeout(e) {
		t.Fatal("unrelated label was blocked", e)
	}
}

func TestParallelReportBounds(t *testing.T) {
	n := 6
	d := pathReport{Stage: "direct", Lanes: &n}
	if !d.valid() {
		t.Fatal("valid count rejected")
	}
	n = 7
	if d.valid() {
		t.Fatal("invalid count accepted")
	}
	n = -1
	if d.valid() {
		t.Fatal("negative count accepted")
	}
}
