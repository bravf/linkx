//go:build cgo && darwin && linkx_et_test

package easytier

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// This test runs in two separate processes. Only the host is profiled.
// Count the native stream in both directions on exactly one side of each pair.
type labMeter struct {
	net.Conn
	bytes *atomic.Int64
}

func (c labMeter) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	c.bytes.Add(int64(n))
	return n, e
}
func (c labMeter) Write(p []byte) (int, error) {
	n, e := c.Conn.Write(p)
	c.bytes.Add(int64(n))
	return n, e
}

type labPair struct {
	Name, Key string
	Port      uint16
}
type labConfig struct {
	Host, Relay bool
	Pairs       []labPair
}

func TestCapacityLab(t *testing.T) {
	var cfg labConfig
	dec := json.NewDecoder(os.Stdin)
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(dec.Decode(&cfg))
	n := len(cfg.Pairs)
	if n < 1 || n > 30 || !load(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("bad test configuration")
	}
	var meter, reconnects atomic.Int64
	report := func(phase string) {
		var ru syscall.Rusage
		check(syscall.Getrusage(syscall.RUSAGE_SELF, &ru))
		cpu := ru.Utime.Nano() + ru.Stime.Nano()
		fmt.Printf("LAB %s %d %d %d %d\n", phase, cpu, meter.Load(), runtime.NumGoroutine(), reconnects.Load())
	}
	command := func(want string) {
		var cmd string
		check(dec.Decode(&cmd))
		if cmd != want {
			t.Fatal("unexpected phase")
		}
	}
	runtime.GC()
	report("base")
	command("start")
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	pairs := make([]Pair, n)
	streams := make([]net.Conn, n)
	for i, p := range cfg.Pairs {
		if p.Port == 0 {
			t.Fatal("missing port")
		}
		e := Engine{local: true}
		var err error
		if cfg.Relay && !cfg.Host {
			addr, stop, err := FixtureSeed(ctx, p.Name)
			check(err)
			t.Cleanup(stop)
			tcp, err := net.ResolveTCPAddr("tcp4", addr)
			check(err)
			e.seedPort = uint16(tcp.Port)
			fmt.Printf("LAB seed %d\n", e.seedPort)
			pairs[i], err = e.start(ctx, false, p.Name, p.Key)
			check(err)
		} else if !cfg.Relay && cfg.Host {
			e.listen = p.Port
			pairs[i], err = e.start(ctx, true, p.Name, p.Key)
			check(err)
		} else {
			addr := fmt.Sprintf("127.0.0.1:%d", p.Port)
			pairs[i], err = e.Start(ctx, cfg.Host, p.Name, p.Key, func(c context.Context) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(c, "tcp4", addr)
				if err != nil {
					return nil, err
				}
				reconnects.Add(1)
				return labMeter{conn, &meter}, nil
			})
			check(err)
		}
		t.Cleanup(pairs[i].Close)
	}
	report("prepared")
	command("connect")
	parallel := func(fn func(int) error) {
		var wg sync.WaitGroup
		errors := make(chan error, n)
		for i := range pairs {
			wg.Go(func() {
				if err := fn(i); err != nil {
					errors <- err
				}
			})
		}
		wg.Wait()
		close(errors)
		for err := range errors {
			check(err)
		}
	}
	parallel(func(i int) error {
		c, err := pairs[i].Connect(ctx)
		if err != nil {
			return err
		}
		streams[i] = c
		return nil
	})
	for _, c := range streams {
		t.Cleanup(func() { c.Close() })
	}
	verify := func(round byte) {
		parallel(func(i int) error {
			c := streams[i]
			if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return err
			}
			defer c.SetDeadline(time.Time{})
			want := [2]byte{byte(i), round}
			var got [2]byte
			if !cfg.Host {
				if _, err := c.Write(want[:]); err != nil {
					return err
				}
			}
			if _, err := io.ReadFull(c, got[:]); err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("wrong session or sequence")
			}
			if cfg.Host {
				_, err := c.Write(got[:])
				return err
			}
			return nil
		})
	}
	verify(1)
	if cfg.Host {
		want := "direct"
		if cfg.Relay {
			want = "relay"
		}
		for _, pair := range pairs {
			a, ok := pair.(*assistedPair)
			if !ok {
				a = &assistedPair{Pair: pair}
			}
			for a.TargetPath() != want {
				if ctx.Err() != nil {
					t.Fatal("unexpected native path")
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	runtime.GC()
	report("ready")
	command("sample")
	report("sample")
	command("end")
	report("end")
	verify(2)
	report("verified")
	command("close")
	for _, c := range streams {
		c.Close()
	}
	for _, p := range pairs {
		p.Close()
	}
	runtime.GC()
	report("closed")
	command("exit")
}
