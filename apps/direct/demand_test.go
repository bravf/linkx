package main

import (
	"context"
	"testing"
	"time"
)

func TestDemandLifecycle(t *testing.T) {
	m := &manager{links: map[string]*link{}}
	peer, _ := randomID()
	id, _ := randomID()
	nonce, _ := randomID()
	m.cfg.Peers = []trust{{device: device{ID: peer}}}
	l := m.newLink(true, "", peer)
	defer l.cancel()
	l.online = true
	m.links[peer] = l
	l.remote = []service{{ID: id, Generation: 9}}
	if l.canUse(id, 8) || !l.canUse(id, 9) {
		t.Fatal("wrong grant generation")
	}
	m.cfg.Peers[0].NoAccess = true
	if l.canUse(id, 9) {
		t.Fatal("paused receiver")
	}
	m.cfg.Peers[0].NoAccess = false
	if err := l.demandMessage(message{Kind: "wake-v1", ID: nonce, Key: id, Name: "9"}); err != nil || l.inbound != nil {
		t.Fatal("ungranted wake")
	}
	if msg := <-l.queue; msg.Kind != "withdraw-v1" || msg.ID != nonce {
		t.Fatal("ungranted request did not receive rejection")
	}
	ctx, cancel := context.WithCancel(l.ctx)
	defer cancel()
	l.grants[id] = &grant{generation: 10, ctx: ctx, cancel: cancel}
	if err := l.demandMessage(message{Kind: "wake-v1", ID: nonce, Key: id, Name: "9"}); err != nil || l.inbound != nil {
		t.Fatal("stale wake")
	}
	in := l.newDemand(true, nonce)
	out := l.newDemand(false, id)
	now := time.Now()
	in.idleSince = now.Add(-networkIdle)
	in.refs = 1
	if in.expired(now, 0) {
		t.Fatal("reaped an opening flow")
	}
	in.refs = 0
	if in.expired(now.Add(networkIdle), 1) || in.expired(now.Add(networkIdle+time.Second), 0) {
		t.Fatal("reaped a live network")
	}
	if !in.expired(now.Add(2*networkIdle), 0) {
		t.Fatal("idle network not reaped")
	}
	in.retire(false)
	if in.ctx.Err() == nil || !out.current() {
		t.Fatal("retired reverse network")
	}
	if err := l.demandMessage(message{Kind: "withdraw-v1", ID: nonce}); err != nil || !out.current() {
		t.Fatal("late withdrawal hit another generation")
	}
	if err := l.demandMessage(message{Kind: "withdraw-v1", ID: id}); err != nil || out.ctx.Err() == nil {
		t.Fatal("withdraw did not apply")
	}
}

func TestSharedUsage(t *testing.T) {
	var usage sharingUsage
	finish := usage.start()
	usage.add(10000, true)
	usage.add(30000, false)
	now := time.Now()
	if v := usage.snapshot(now); !v.Recent || v.Upload != 2000 || v.Open != 1 {
		t.Fatal(v)
	}
	if v := usage.snapshot(now.Add(6 * time.Second)); !v.Recent || v.Upload != 0 {
		t.Fatal(v)
	}
	if v := usage.snapshot(now.Add(11 * time.Second)); v.Recent || v.Open != 1 {
		t.Fatal(v)
	}
	finish()
	if usage.snapshot(now).Open != 0 {
		t.Fatal("stream counter retained")
	}
}

// Simultaneous cold callers should produce only one wake. Losing one caller
// must not cancel the remaining waiters, losing all must withdraw the lease.
func TestDemandCollapse(t *testing.T) {
	peer, _ := randomID()
	id, _ := randomID()
	m := &manager{links: map[string]*link{}}
	m.cfg.Peers = []trust{{device: device{ID: peer}}}
	l := m.newLink(true, "", peer)
	l.online = true
	l.remote = []service{{ID: id, Generation: 4}}
	m.links[peer] = l
	defer l.cancel()
	const count = 24
	done := make(chan error, count)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range count {
		go func() { _, e := l.openDemand(ctx, id, 4); done <- e }()
	}
	var wake message
	select {
	case wake = <-l.queue:
	case <-time.After(time.Second):
		t.Fatal("no wake")
	}
	if wake.Kind != "wake-v1" || wake.Name != "4" {
		t.Fatal("wrong wake")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		joined := l.outbound != nil && l.outbound.refs == count
		m.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("callers not coalesced")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	for range count {
		if e := <-done; e == nil {
			t.Fatal("unadmitted stream")
		}
	}
	if l.outbound != nil || len(l.queue) != 1 {
		t.Fatal("unexpected membership or redundant wakes")
	}
	if leave := <-l.queue; leave.Kind != "leave-v1" || leave.ID != wake.ID {
		t.Fatal("wrong lease retired")
	}
}
