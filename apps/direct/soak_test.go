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
	"strconv"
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
	return loadFrom(m, 0, bulk)
}
func loadFrom(m *manager, index int, bulk bool) (time.Duration, string, error) {
	m.mu.Lock()
	l := m.links[m.cfg.Peers[index].ID]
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
	} else if raw := os.Getenv("LINKX_LOAD_MINUTES"); raw != "" {
		mins, e := strconv.Atoi(raw)
		if e != nil || mins <= 0 || time.Duration(mins) > duration/time.Minute {
			t.Fatal("invalid bounded load time")
		}
		duration = time.Duration(mins) * time.Minute
	}
	if mode == "busy" {
		host.mu.Lock()
		host.upload = fair.New(rate.NewLimiter(6250000, 128<<10), machineFlows)
		host.mu.Unlock()
	}
	start := time.Now()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed, done, overloaded int
	var latencies = map[string][]time.Duration{}
	sample := func() {
		mu.Lock()
		defer mu.Unlock()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		fds, _ := os.ReadDir("/dev/fd")
		t.Logf("elapsed=%v online=%d/100 open=%d goroutines=%d heap=%d fds=%d responses=%d failed=%d noFreeSlot=%d", time.Since(start).Round(time.Second), ready(), len(host.flows), runtime.NumGoroutine(), mem.HeapAlloc, len(fds), done, failed, overloaded)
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
						overloaded++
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
	if mode == "online" && duration >= time.Hour {
		// Go through a new, mutually authenticated business handshake after
		// the original certificates have expired, using the existing pairing.
		// The first 30 directions were prewarmed. Check both reuse and
		// fresh admission with the renewed certificate.
		for _, v := range visitors[:30] {
			v.mu.Lock()
			l := v.links[v.cfg.Peers[0].ID]
			ok := l != nil && l.outbound != nil && l.outbound.mux != nil && l.perf.networks.Load() == 1 && l.perf.recovered.Load() == 0
			v.mu.Unlock()
			if !ok {
				t.Error("warm session lost during hour online")
			}
		}
		if _, _, err := loadRequest(visitors[0], false); err != nil {
			t.Error("warm visit after renewal", err)
		}
		if _, _, err := loadRequest(visitors[30], false); err != nil {
			t.Error("first access after certificate renewal", err)
		} else {
			t.Log("verified service response after an hour online")
		}
	}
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
	if mode != "online" {
		counts := map[string]int{}
		for i, v := range visitors[:30] {
			v.mu.Lock()
			l := v.links[v.cfg.Peers[0].ID]
			proto := "missing"
			if l != nil {
				if report := l.localReport().Outbound; report != nil && report.Protocol != "" {
					proto = report.Protocol
				}
				if failed > 0 && (proto == "missing" || l.perf.failures.Load() > 0) {
					t.Logf("visitor %d transport=%s opens=%d waitFailures=%d events=%v", i, proto, l.perf.open.n.Load(), l.perf.openFailures.Load(), v.logs[:min(4, len(v.logs))])
				}
			}
			counts[proto]++
			v.mu.Unlock()
		}
		t.Log("final active transports", counts)
	}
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

// Check both the native network and QUIC session throughout true inactivity.
func checkIdleReopen(t *testing.T, host, visitor *manager, ready func() int, direct bool) {
	t.Helper()
	inspect := func(m *manager, peer string, shared bool) (*link, *demandNetwork, string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		l := m.links[peer]
		if l == nil || !l.admitting(time.Now()) {
			t.Fatal("control lost")
		}
		network, trace := l.outbound, l.localReport().Outbound
		if shared {
			network, trace = l.inbound, l.localReport().Inbound
		}
		if trace == nil {
			return l, network, ""
		}
		return l, network, trace.Protocol
	}
	if _, _, err := loadRequest(visitor, false); err != nil {
		t.Fatal("initial visit", err)
	}
	host.mu.Lock()
	hID := host.cfg.Self.ID
	host.mu.Unlock()
	visitor.mu.Lock()
	vID := visitor.cfg.Self.ID
	visitor.mu.Unlock()
	a, out, proto := inspect(visitor, hID, false)
	b, in, other := inspect(host, vID, true)
	if proto != "quic" || other != "quic" {
		t.Fatal("missing QUIC", proto, other)
	}
	expected := "relay"
	if direct {
		expected = "direct"
	}
	confirmed := func(m *manager, n *demandNetwork) serviceSession {
		m.mu.Lock()
		defer m.mu.Unlock()
		if n.current() && n.route() == expected && (!direct || time.Since(n.peerDirect) <= 12*time.Second) &&
			n.refs == 0 && n.mux != nil && n.mux.NumStreams() == 0 {
			return n.mux
		}
		return nil
	}
	deadline := time.Now().Add(30 * time.Second)
	for confirmed(visitor, out) == nil || confirmed(host, in) == nil {
		if time.Now().After(deadline) {
			t.Fatal("idle route not confirmed", expected)
		}
		time.Sleep(200 * time.Millisecond)
	}
	left, right := confirmed(visitor, out), confirmed(host, in)
	if left == nil || right == nil {
		t.Fatal("path changed before idle")
	}
	for _, mins := range []int{6, 30} {
		start := time.Now()
		t.Logf("idle %s for %d minutes, no application streams", expected, mins)
		for time.Since(start) < time.Duration(mins)*time.Minute+time.Second {
			time.Sleep(time.Second)
			if confirmed(visitor, out) != left || confirmed(host, in) != right || ready() != 100 {
				t.Fatal("lost network, session or control during idle", expected, time.Since(start))
			}
		}
		elapsed, route, err := loadRequest(visitor, true)
		current, next, _ := inspect(visitor, hID, false)
		remote, accepted, _ := inspect(host, vID, true)
		if err != nil || route != expected || current != a || remote != b || next != out || accepted != in {
			t.Fatal("revisit failed or rebuilt network", route, err)
		}
		deadline = time.Now().Add(5 * time.Second)
		for confirmed(visitor, out) != left || confirmed(host, in) != right {
			if time.Now().After(deadline) {
				t.Fatal("changed QUIC session or leaked stream")
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Logf("reused original %s QUIC session after %v; 256 KiB verified, first byte %v", expected, time.Since(start), elapsed)
		if os.Getenv("LINKX_IDLE_SHORT") == "1" {
			return
		}
	}
}
