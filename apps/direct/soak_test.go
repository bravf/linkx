//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"
	"linkx.local/cloud/fair"
)

func init() {
	demoTimeout = time.Minute
	small, bulk := string(bytes.Repeat([]byte("s"), 16<<10)), string(bytes.Repeat([]byte("b"), 256<<10))
	demoResponse = func(line []byte) string {
		switch {
		case bytes.HasPrefix(line, []byte("GET /small ")):
			return small
		case bytes.HasPrefix(line, []byte("GET /bulk ")):
			return bulk
		default:
			return demoPage
		}
	}
}
func loadRequest(m *manager, bulk bool) (time.Duration, string, error) {
	m.mu.Lock()
	l := m.links[m.cfg.Peers[0].ID]
	if l == nil || !l.admitting(time.Now()) || len(l.remote) != 1 || !l.reserve() {
		m.mu.Unlock()
		return 0, "", net.ErrClosed
	}
	s := l.remote[0]
	m.mu.Unlock()
	path, size, mark := "small", 16<<10, byte('s')
	if bulk {
		path, size, mark = "bulk", 256<<10, 'b'
	}
	ctx, end := context.WithTimeout(context.Background(), 45*time.Second)
	defer end()
	a, b := net.Pipe()
	defer a.Close()
	a.SetDeadline(time.Now().Add(45 * time.Second))
	start := time.Now()
	go l.dial(ctx, s, netip.AddrPort{}, b)
	if _, err := fmt.Fprintf(a, "GET /%s HTTP/1.1\r\n\r\n", path); err != nil {
		return 0, "", err
	}
	r := bufio.NewReader(a)
	if _, err := r.Peek(1); err != nil {
		return 0, "", err
	}
	first := time.Since(start)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(size+1)))
	if err != nil || resp.StatusCode != 200 || len(data) != size || bytes.Count(data, []byte{mark}) != size {
		return 0, "", fmt.Errorf("payload mismatch %d", len(data))
	}
	m.mu.Lock()
	route, _ := l.demandStatus()
	m.mu.Unlock()
	return first, route, nil
}
func soak(t *testing.T, mode string, host *manager, visitors []*manager, ready func() int) {
	duration := map[string]time.Duration{"online": time.Hour, "busy": 30 * time.Minute, "mixed": 24 * time.Hour, "smoke": 6 * time.Second}[mode]
	if duration == 0 {
		t.Fatal("unknown load profile")
	}
	preview := os.Getenv("LINKX_SHORT_LOAD") == "1"
	if preview {
		duration = 10 * time.Second
	}
	if mode == "busy" {
		host.mu.Lock()
		host.upload = fair.New(rate.NewLimiter(6250000, 128<<10), machineFlows)
		host.mu.Unlock()
	}
	start := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed, done int
	var latencies = map[string][]time.Duration{}
	sample := func() {
		mu.Lock()
		defer mu.Unlock()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		t.Logf("elapsed=%v online=%d/100 open=%d goroutines=%d heap=%d responses=%d failed=%d", time.Since(start).Round(time.Second), ready(), len(host.flows), runtime.NumGoroutine(), mem.HeapAlloc, done, failed)
		for k, v := range latencies {
			slices.Sort(v)
			t.Logf("%s n=%d first byte p50=%v p95=%v", k, len(v), v[len(v)/2], v[(len(v)-1)*95/100])
		}
		clear(latencies)
	}
	if mode != "online" {
		for i, v := range visitors[:30] {
			slots := make(chan struct{}, 6)
			wg.Go(func() {
				interval := 500 * time.Millisecond
				if mode == "mixed" || mode == "smoke" {
					interval = 2 * time.Second
				}
				tick := time.NewTicker(interval)
				defer tick.Stop()
				for round := 0; time.Since(start) < duration; round++ {
					bulk := mode == "mixed" && (round+i)%60 == 0 || mode == "busy" && time.Since(start) > duration/2 && (round+i)%20 == 0
					select {
					case slots <- struct{}{}:
						wg.Go(func() {
							defer func() { <-slots }()
							elapsed, path, err := loadRequest(v, bulk)
							mu.Lock()
							defer mu.Unlock()
							if err != nil {
								failed++
								if failed <= 5 {
									t.Log("request", i, err)
								}
								return
							}
							done++
							class := path + "/small"
							if bulk {
								class = path + "/bulk"
							}
							latencies[class] = append(latencies[class], elapsed)
						})
					default:
						mu.Lock()
						failed++
						mu.Unlock()
					}
					<-tick.C
				}
			})
		}
	}
	for round := 1; time.Since(start) < duration; round++ {
		time.Sleep(min(time.Minute, time.Until(start.Add(duration))))
		if mode == "mixed" && (round%15 == 0 || preview) {
			// Exercise re-registration of an idle peer and network notifications.
			m := visitors[30+round/15%70]
			m.mu.Lock()
			m.links[m.cfg.Peers[0].ID].stop()
			m.bus.cancel()
			m.bus = nil
			m.start(m.cfg.Peers[0])
			m.mu.Unlock()
			host.mu.Lock()
			for _, l := range host.links {
				l.checkWake(time.Now())
			}
			host.mu.Unlock()
			deadline := time.Now().Add(30 * time.Second)
			for ready() != 100 && time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
			}
		}
		sample()
		if ready() != 100 {
			t.Error("device offline")
		}
	}
	wg.Wait()
	// The client can read Content-Length before the server processes the FIN.
	drainUntil := time.Now().Add(15 * time.Second)
	for {
		open := len(host.flows)
		for _, v := range visitors {
			open += len(v.flows)
		}
		if open == 0 {
			break
		}
		if time.Now().After(drainUntil) {
			t.Errorf("%d reservations did not drain", open)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	sample()
	if failed != 0 || (mode != "online" && done == 0) {
		t.Fail()
	}
}

// Recreate control sessions with the same identities. No native traffic is
// opened. Every round must retire the previous generation before returning.
func cycleOnline(t *testing.T, host *manager, visitors []*manager, ready func() int) {
	all := append([]*manager{host}, visitors...)
	for round := 1; round <= 10; round++ {
		for _, m := range all {
			m.mu.Lock()
			m.bus.cancel()
			m.bus = nil
			for id, l := range m.links {
				l.stop()
				delete(m.links, id)
			}
			if len(m.flows) != 0 {
				t.Fatal("flow reservation leaked")
			}
			m.mu.Unlock()
		}
		time.Sleep(150 * time.Millisecond)
		for _, m := range all {
			m.mu.Lock()
			for _, p := range m.cfg.Peers {
				m.start(p)
			}
			m.mu.Unlock()
		}
		deadline := time.Now().Add(30 * time.Second)
		for ready() != len(visitors) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
		current := ready()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		fds, _ := os.ReadDir("/dev/fd")
		t.Logf("cycle %d online=%d goroutines=%d heap=%d fds=%d", round, current, runtime.NumGoroutine(), mem.HeapAlloc, len(fds))
		if current != len(visitors) {
			t.Fatal("did not recover")
		}
	}
}
