package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func warmFixture(t *testing.T, count int) (*network, []*link) {
	t.Helper()
	m := &manager{links: map[string]*link{}, joinSlots: make(chan struct{}, 4), hostSlots: make(chan struct{}, 4)}
	n := &network{m: m, ready: true, entries: map[entryKey]*localEntry{}, origins: map[entryKey]route{}}
	m.network = n
	var links []*link
	for i := range count {
		id := fmt.Sprint("peer", i)
		m.cfg.Peers = append(m.cfg.Peers, trust{device: device{ID: id, Name: id}})
		l := m.newLink(false, "", id)
		t.Cleanup(l.cancel)
		l.online = true
		l.sessionKeys = &sessionKeys{}
		l.remote = []service{{ID: "one", Generation: 1}, {ID: "two", Generation: 2}}
		m.links[id] = l
		links = append(links, l)
		for _, s := range l.remote {
			n.active = append(n.active, route{link: l, svc: s})
		}
	}
	return n, links
}

func TestPrewarmAllEligible(t *testing.T) {
	n, links := warmFixture(t, 10)
	now := time.Now()
	for range 5 {
		n.prewarm(now)
	}
	for _, l := range links {
		if l.outbound == nil || !l.outbound.warm || l.outbound.refs != 0 || len(l.queue) != 1 || (<-l.queue).Kind != "wake-v1" {
			t.Fatal("expected exactly one warm request per direction", l.peerID)
		}
	}
	if len(n.m.joinSlots) != 0 {
		t.Fatal("visitor reserved a slot while waiting for approval")
	}
	// An earlier candidate must never tear down a new generation.
	l := links[0]
	old := l.outbound
	old.retire(false)
	n.prewarm(l.prewarm.retryAt.Add(-time.Millisecond))
	if l.outbound != nil || l.prewarm.retryAt.Sub(now) < 15*time.Second {
		t.Fatal("premature retry")
	}
	n.prewarm(l.prewarm.retryAt)
	if l.outbound == nil || l.outbound == old {
		t.Fatal("missing retry")
	}
	old.retire(true)
	if l.outbound == nil {
		t.Fatal("late cleanup retired replacement")
	}
	l.outbound.retire(false)
	n.prewarm(now.Add(time.Hour))
	if l.outbound != nil {
		t.Fatal("unbounded retry")
	}
}

func TestPrewarmEntryAndWildcard(t *testing.T) {
	n, links := warmFixture(t, 3)
	n.active = nil
	a, b, c := links[0], links[1], links[2]
	k := entryKey{a.peerID, "one"}
	n.entries[k] = &localEntry{l: a, svc: a.remote[0]}
	for _, l := range []*link{b, c} {
		s := service{ID: "wild", Generation: 1, Domain: "*.test.example", Dynamic: true, Port: 443}
		l.remote = []service{s}
		n.origins[entryKey{l.peerID, s.ID}] = route{link: l, svc: s}
	}
	n.prewarm(time.Now())
	if a.outbound == nil || b.outbound != nil || c.outbound != nil {
		t.Fatal("listener or inactive zone")
	}
	delete(n.entries, k)
	n.activeZones = []string{"*.test.example"}
	n.prewarm(time.Now())
	if a.outbound != nil || b.outbound == nil || c.outbound != nil {
		t.Fatal("removed listener or shared zone ownership")
	}
	n.m.cfg.Peers[1], n.m.cfg.Peers[2] = n.m.cfg.Peers[2], n.m.cfg.Peers[1]
	n.prewarm(time.Now())
	if b.outbound != nil || c.outbound == nil {
		t.Fatal("wrong owner after reorder")
	}
	n.m.cfg.Peers[2].Paused = true
	delete(n.origins, entryKey{c.peerID, "wild"})
	n.prewarm(time.Now())
	if b.outbound != nil || c.outbound != nil {
		t.Fatal("paused peer or revoked zone warmed")
	}
}

func TestWarmAdmissionRecheck(t *testing.T) {
	for _, change := range []string{"route", "generation", "frozen", "disabled"} {
		t.Run(change, func(t *testing.T) {
			n, links := warmFixture(t, 1)
			l := links[0]
			n.prewarm(time.Now())
			d := l.outbound
			switch change {
			case "route":
				n.active = nil
			case "generation":
				l.remote[0].Generation++
			case "frozen":
				l.resync = "pending"
			case "disabled":
				n.m.cfg.RemoteOff = true
			}
			// A nil factory must never be reached for a stale grant.
			d.run(nil)
			if l.outbound != nil || len(n.m.joinSlots) != 0 {
				t.Fatal("stale task or leaked slot")
			}
		})
	}
}

func TestWarmPageCoalesces(t *testing.T) {
	n, links := warmFixture(t, 10)
	n.prewarm(time.Now())
	l := links[9]
	d := l.outbound
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const requests = 30
	done := make(chan error, requests)
	for range requests {
		go func() { _, err := l.openDemand(ctx, "two", 2); done <- err }()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		n.m.mu.Lock()
		n.prewarm(time.Now())
		ok := l.outbound == d && !d.warm && d.refs == requests && len(l.queue) == 1
		n.m.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("page did not reuse one wake")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	for range requests {
		if <-done == nil {
			t.Fatal("unapproved request opened")
		}
	}
}

func TestIdleRelayPressureAndReferences(t *testing.T) {
	n, links := warmFixture(t, 1)
	n.prewarm(time.Now())
	l := links[0]
	d := l.outbound
	d.established = true
	d.path.Store("relay")
	now := time.Now()
	d.idleSince = now.Add(-48 * time.Hour)
	if d.maintainSeed(now, 0) {
		t.Fatal("idle relay retired")
	}
	d.pressure.Store(true)
	d.refs = 1
	if d.maintainSeed(now, 0) {
		t.Fatal("lost reserved request")
	}
	d.refs = 0
	d.pressure.Store(true)
	if d.maintainSeed(now.Add(time.Minute), 1) {
		t.Fatal("lost live stream")
	}
	d.pressure.Store(true)
	if d.maintainSeed(now.Add(time.Minute+2*time.Second), 0) {
		t.Fatal("no idle grace")
	}
	d.pressure.Store(true)
	if !d.maintainSeed(now.Add(time.Minute+3*time.Second), 0) {
		t.Fatal("failed to release idle relay")
	}
	d.retire(true)
	n.prewarm(now.Add(time.Hour))
	if l.outbound != nil {
		t.Fatal("pressure loop")
	}
}

func TestWarmEligibilityChangesRespectDirection(t *testing.T) {
	n, links := warmFixture(t, 1)
	l := links[0]
	now := time.Now()
	in := l.newDemand(true, "incoming")
	n.prewarm(now)
	out := l.outbound
	if out == nil {
		t.Fatal("no outbound prewarm")
	}
	out.established = true
	out.path.Store("relay")
	out.refs = 1
	active := n.active
	n.active = nil
	n.prewarm(now)
	if !out.current() {
		t.Fatal("route refresh evicted an in-use network")
	}
	out.refs = 0
	n.prewarm(now)
	if out.current() || !in.current() {
		t.Fatal("loss of last entry must release only the unused outbound direction")
	}
	n.active = active
	n.prewarm(now)
	if l.outbound == nil || l.outbound == out || !in.current() {
		t.Fatal("restored route did not get a fresh network")
	}
	// Once a relay has yielded, a route refresh must not steal capacity back.
	l.prewarm.yielded = true
	l.outbound.retire(true)
	n.active = nil
	n.prewarm(now)
	n.active = active
	n.prewarm(now.Add(time.Hour))
	if l.outbound != nil || !in.current() {
		t.Fatal("automatic reclaim after yielding")
	}
}

func TestWarmHostRejectsStaleGrant(t *testing.T) {
	n, links := warmFixture(t, 1)
	l := links[0]
	s := l.remote[0]
	old := &grant{svc: s, ctx: l.ctx, generation: 1}
	l.grants[s.ID] = &grant{svc: s, ctx: l.ctx, generation: 2}
	in := l.newDemand(true, "stale")
	in.run(old)
	if l.inbound != nil || len(n.m.hostSlots) != 0 || len(l.queue) != 1 || (<-l.queue).Kind != "withdraw-v1" {
		t.Fatal("host admitted an obsolete grant or retained a slot")
	}
}
