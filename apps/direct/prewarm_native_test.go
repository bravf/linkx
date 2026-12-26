//go:build linkx_et_test && cgo && (darwin || windows)

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// Model the helper confirming the actual winning routes, without changing
// system routes. TestDemandDesktop exercises the actual helper separately.
func installTestRoutes(t *testing.T, m *manager, count int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	routes := m.desired(nil)
	if len(routes) != count || m.network != nil {
		t.Fatal("unexpected test routes", len(routes), count)
	}
	n := &network{m: m, ready: true, active: routes}
	m.network = n
	t.Cleanup(func() { m.mu.Lock(); m.network = nil; m.mu.Unlock() })
	n.prewarm(time.Now())
}

func awaitWarm(t *testing.T, central *manager, leaves []*manager, reverse bool) {
	t.Helper()
	start := time.Now()
	peak := 0
	for {
		central.mu.Lock()
		slots := central.hostSlots
		if reverse {
			slots = central.joinSlots
		}
		peak = max(peak, len(slots))
		got := 0
		for _, p := range central.cfg.Peers[:len(leaves)] {
			l := central.links[p.ID]
			d := l.inbound
			if reverse {
				d = l.outbound
			}
			if d != nil && d.mux != nil && d.mux.NumStreams() == 0 && d.refs == 0 {
				got++
			}
		}
		central.mu.Unlock()
		if peak > 4 {
			t.Fatal("startup budget exceeded")
		}
		if got == len(leaves) {
			// The two endpoints publish readiness independently. Network
			// starts are counted per link (both directions combined).
			both := true
			for i, v := range leaves {
				m, idx := v, 0
				if reverse {
					m, idx = central, i
				}
				m.mu.Lock()
				l := m.links[m.cfg.Peers[idx].ID]
				d := l.outbound
				expected := uint64(1)
				if l.inbound != nil {
					expected++
				}
				opens, starts := l.perf.open.n.Load(), uint64(l.perf.networks.Load())
				ok := d != nil && d.warm && d.mux != nil && d.mux.NumStreams() == 0 && d.refs == 0
				m.mu.Unlock()
				if opens != 0 || starts > expected {
					t.Fatalf("visitor %d: starts=%d want=%d opens=%d", i, starts, expected, opens)
				}
				both = both && ok && starts == expected
			}
			if both {
				break
			}
		}
		if time.Since(start) > 50*time.Second {
			t.Fatal("not ready on both sides", got, len(leaves))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("prewarm reverse=%v ready=%d/%d elapsed=%v peakStarts=%d applicationOpens=0", reverse, len(leaves), len(leaves), time.Since(start), peak)
}

func checkWarmDirections(t *testing.T, host *manager, visitors []*manager, direct bool) {
	t.Helper()
	for _, v := range visitors {
		installTestRoutes(t, v, 1)
	}
	awaitWarm(t, host, visitors, false)
	for i, v := range visitors {
		id, _ := randomID()
		v.mu.Lock()
		v.cfg.Rules = []rule{{service: service{ID: id, Name: "reverse", IP: fmt.Sprintf("172.29.250.%d", i+1), Port: 8080}, Enabled: true, Peers: []string{v.cfg.Peers[0].ID}}}
		v.syncAll()
		v.mu.Unlock()
	}
	end := time.Now().Add(10 * time.Second)
	for {
		host.mu.Lock()
		n := len(host.desired(nil))
		host.mu.Unlock()
		if n == len(visitors) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("missing reverse grants", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	installTestRoutes(t, host, len(visitors))
	awaitWarm(t, host, visitors, true)
	for _, v := range append([]*manager{host}, visitors...) {
		v.mu.Lock()
		for _, e := range v.logs {
			if strings.HasPrefix(e.Event, "对方访问") {
				t.Error("prewarm contacted origin")
			}
		}
		v.mu.Unlock()
	}
	for i, v := range visitors {
		if _, _, err := loadFrom(host, i, false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadRequest(v, false); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("direct fixture=%v, %d bidirectional bodies verified", direct, 2*len(visitors))
}

// Keep 32 real streams open with an incomplete HTTP header. The 33rd
// direction can only enter after one of the original clients goes idle.
func checkWarmPressure(t *testing.T, host *manager, vs []*manager, retry bool) {
	t.Helper()
	for _, v := range vs[:32] {
		installTestRoutes(t, v, 1)
	}
	awaitWarm(t, host, vs[:32], false)
	conns := make([]net.Conn, 32)
	paths := make([]*demandNetwork, 32)
	for i, v := range vs[:32] {
		v.mu.Lock()
		l := v.links[v.cfg.Peers[0].ID]
		s := l.remote[0]
		paths[i] = l.outbound
		ok := l.reserve()
		v.mu.Unlock()
		if !ok {
			t.Fatal("reserve stream")
		}
		c, b := net.Pipe()
		conns[i] = c
		defer c.Close()
		c.SetDeadline(time.Now().Add(55 * time.Second))
		go l.dial(t.Context(), s, netip.AddrPort{}, b)
		if _, err := io.WriteString(c, "GET /small HTTP/1.1\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(c net.Conn) {
		t.Helper()
		if _, err := io.WriteString(c, "\r\n"); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(c)
		if err != nil || !bytes.HasSuffix(data, bytes.Repeat([]byte("s"), 16<<10)) {
			t.Fatal("lost original response", len(data), err)
		}
		c.Close()
	}
	next := vs[32]
	installTestRoutes(t, next, 1)
	deadline := time.Now().Add(16 * time.Second)
	for {
		pressure := false
		for i, v := range vs[:32] {
			v.mu.Lock()
			d := paths[i]
			ok := d.current() && d.refs == 1 && d.mux != nil && d.mux.NumStreams() == 1
			pressure = pressure || d.pressure.Load()
			v.mu.Unlock()
			if !ok {
				t.Fatal("active path interrupted", i)
			}
		}
		if pressure {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no gateway pressure")
		}
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(3500 * time.Millisecond)
	next.mu.Lock()
	queued := next.links[next.cfg.Peers[0].ID].outbound
	pending := queued != nil && !queued.established
	next.mu.Unlock()
	if !pending {
		t.Fatal("33rd admission should still be pending")
	}
	t.Logf("all streams protected, queued for %s", time.Since(queued.began))
	finish(conns[0])
	freed := time.Now()
	deadline = freed.Add(15 * time.Second)
	if retry {
		deadline = freed.Add(50 * time.Second)
	}
	var sawRelease bool
	refresh := time.Now()
	for {
		now := time.Now()
		next.mu.Lock()
		// The isolated fixture has no OS route helper. Simulate its regular
		// acknowledgement so the production retry policy runs unmodified.
		if retry && !now.Before(refresh) {
			next.network.prewarm(now)
			refresh = now.Add(time.Second)
		}
		l := next.links[next.cfg.Peers[0].ID]
		d := l.outbound
		attempts := l.prewarm.attempts
		ready := d != nil && d.current() && d.mux != nil
		first := queued.current()
		next.mu.Unlock()
		if !sawRelease {
			vs[0].mu.Lock()
			sawRelease = !paths[0].current()
			vs[0].mu.Unlock()
			if sawRelease {
				t.Logf("idle direction retired after %s", time.Since(freed))
			}
		}
		if !sawRelease && time.Since(freed) > 15*time.Second {
			t.Fatal("idle direction did not yield")
		}
		if ready {
			if retry && (first || attempts != 2) || !retry && (!first || attempts != 1) {
				t.Fatal("unexpected admission attempt", attempts)
			}
			t.Logf("33rd direction ready after %s, attempts=%d", time.Since(freed), attempts)
			break
		}
		if !retry && !first || now.After(deadline) {
			next.mu.Lock()
			t.Logf("events=%v", next.logs[:min(5, len(next.logs))])
			next.mu.Unlock()
			t.Fatal("did not admit 33rd direction after releasing one stream", attempts)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, _, err := loadRequest(next, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range conns[1:] {
		finish(c)
	}
	v := vs[0]
	v.mu.Lock()
	v.network.prewarm(time.Now().Add(time.Hour))
	l := v.links[v.cfg.Peers[0].ID]
	released := l.outbound == nil && l.prewarm.yielded
	v.mu.Unlock()
	if !released {
		t.Fatal("pressure release or suppression missing")
	}
	if _, _, err := loadRequest(v, false); err != nil {
		t.Fatal("on-demand reopen", err)
	}
	t.Log("32 held streams verified, queued visitor admitted, no automatic rebuild, on-demand revisit succeeded")
}

// All 100 grants have a usable route, but the isolated gateway can only
// serve 32 relay directions. Empty rooms must not enter a rebuild loop.
func checkWarmCrowd(t *testing.T, vs []*manager, ready func() int) {
	t.Helper()
	for _, v := range vs {
		installTestRoutes(t, v, 1)
	}
	start := time.Now()
	var settled time.Time
	for {
		var pending, live, yielded, exhausted, starts int
		for _, v := range vs {
			v.mu.Lock()
			v.network.prewarm(time.Now())
			l := v.links[v.cfg.Peers[0].ID]
			starts += int(l.perf.networks.Load())
			d := l.outbound
			switch {
			case d != nil && d.mux != nil:
				live++
			case l.prewarm.yielded:
				yielded++
				if d != nil {
					t.Error("restarted yielded relay")
				}
			case d == nil && l.prewarm.attempts >= 2:
				exhausted++
			default:
				pending++
			}
			v.mu.Unlock()
		}
		if ready() != len(vs) || starts > 2*len(vs) {
			t.Fatal("lost control or retry loop", ready(), starts)
		}
		if pending == 0 {
			if settled.IsZero() {
				settled = time.Now()
			}
			if time.Since(settled) > 16*time.Second {
				t.Logf("100 directions: live=%d yielded=%d exhausted=%d starts=%d elapsed=%v", live, yielded, exhausted, starts, time.Since(start))
				if live > 32 || live == 0 || yielded == 0 {
					t.Fatal("unexpected capacity result")
				}
				break
			}
		} else {
			settled = time.Time{}
		}
		if time.Since(start) > 155*time.Second {
			t.Fatal("crowd did not settle", pending, live, yielded, exhausted)
		}
		time.Sleep(time.Second)
	}
	// Verify an actual visitor can use a released room even at full load.
	for _, v := range vs {
		v.mu.Lock()
		yielded := v.links[v.cfg.Peers[0].ID].prewarm.yielded
		v.mu.Unlock()
		if yielded {
			if _, _, err := loadRequest(v, false); err != nil {
				t.Fatal(err)
			}
			t.Log("previously yielded visitor reopened successfully")
			return
		}
	}
}

// Hold the four shared-end startup slots briefly to reproduce a user
// opening a page before the queued wake has been approved.
func checkQueuedPage(t *testing.T, host, visitor *manager) {
	t.Helper()
	for range cap(host.hostSlots) {
		host.hostSlots <- struct{}{}
	}
	installTestRoutes(t, visitor, 1)
	visitor.mu.Lock()
	l := visitor.links[visitor.cfg.Peers[0].ID]
	d := l.outbound
	visitor.mu.Unlock()
	if d == nil {
		t.Fatal("no queued request")
	}
	const count = 30
	start := time.Now()
	results := make(chan time.Duration, count)
	for range count {
		go func() {
			first, _, err := loadRequest(visitor, false)
			if err != nil {
				first = 0
			}
			results <- first
		}()
	}
	time.Sleep(2 * time.Second)
	visitor.mu.Lock()
	queued := l.outbound == d && d.refs == count && d.mux == nil && !d.warm && l.perf.networks.Load() == 0
	visitor.mu.Unlock()
	for range cap(host.hostSlots) {
		<-host.hostSlots
	}
	var worst time.Duration
	for range count {
		first := <-results
		if first == 0 {
			t.Error("incomplete page response")
		}
		worst = max(worst, first)
	}
	visitor.mu.Lock()
	defer visitor.mu.Unlock()
	if !queued || d != l.outbound || l.perf.networks.Load() != 1 || l.perf.open.n.Load() != count || l.perf.failures.Load() != 0 {
		t.Fatal("did not reuse queue position and network", queued, l.perf.networks.Load(), l.perf.open.n.Load())
	}
	t.Logf("30 requests, 2s admission hold, one network, worst first byte %v, total %v", worst, time.Since(start))
}
