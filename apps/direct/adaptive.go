package main

import (
	"context"
	"linkx.local/direct/internal/easytier"
	"math/rand/v2"
	"time"
)

func jitter(d time.Duration) time.Duration { return d*4/5 + rand.N(d*2/5+1) }

const laneIdle = 45 * time.Second

// Both ends publish demand on their authenticated control channel. Keep
// two warm lanes so an interactive flow can escape a busy bulk writer.
func (l *link) desiredLanes(now time.Time) int {
	if !l.adaptive {
		return easytier.DataLanes
	}
	if now.UnixMilli() < l.burstUntil.Load() {
		return easytier.DataLanes
	}
	return 2
}
func (l *link) demand(now time.Time) {
	if !l.adaptive || len(l.slots) < 2 {
		return
	}
	if prev := l.burstUntil.Swap(now.Add(laneIdle).UnixMilli()); prev <= now.UnixMilli() {
		l.m.mu.Lock()
		l.notifyDemand()
		if l.online && l.ctx.Err() == nil && l.shareDiagnostic {
			select {
			case l.queue <- l.heartbeat():
			default:
			}
		}
		l.m.mu.Unlock()
	}
}
func (l *link) want(index int, now time.Time) bool {
	if index < l.desiredLanes(now) {
		return true
	}
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	return l.remoteReport != nil && index < l.remoteReport.Want && now.Sub(l.reportAt) < 18*time.Second
}

// Called under the manager lock. Wake all waiting workers without
// per-device polling while the desktop is idle.
func (l *link) notifyDemand() {
	if l.laneWake != nil {
		close(l.laneWake)
	}
	l.laneWake = make(chan struct{})
}
func (l *link) waitDemand(ctx context.Context, index int) bool {
	for ctx.Err() == nil {
		l.m.mu.Lock()
		wake := l.laneWake
		l.m.mu.Unlock()
		if l.want(index, time.Now()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
	}
	return false
}

// Prevent new reservations on both sides and wait for already accepted
// streams before retiring a surplus channel.
func (p *lanePool) drainLane(ctx context.Context, d *directPath) bool {
	p.mu.Lock()
	if d.opening > 0 || d.mux.NumStreams() != 0 {
		p.mu.Unlock()
		return false
	}
	d.draining.Store(true)
	p.mu.Unlock()
	if d.mux.GoAway() != nil {
		return true
	}
	if _, err := d.mux.Ping(); err != nil {
		return true
	}
	for d.mux.NumStreams() > 0 {
		select {
		case <-ctx.Done():
			return true
		case <-d.mux.CloseChan():
			return true
		case <-time.After(time.Second):
		}
	}
	return true
}

func (d *directPath) refresh() {
	d.lastData.Store(0)
	p := d.pendingProbe()
	go func() {
		select {
		case <-p.done:
			d.suspect.Store(!p.ok)
		case <-time.After(1500 * time.Millisecond):
			d.suspect.Store(true)
		}
	}()
}
func (l *link) networkChanged() {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	select {
	case l.queue <- l.heartbeat():
	default:
	}
	if d := l.preferred.Load(); d != nil {
		d.refresh()
		d.pool.refresh()
	}
	l.relayPool.Load().refresh()
	select {
	case l.wakePath <- struct{}{}:
	default:
	}
}
func (p *lanePool) refresh() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.paths {
		if d != nil {
			d.refresh()
		}
	}
}
func (l *link) waitPath(d time.Duration) error {
	select {
	case <-l.ctx.Done():
		return l.ctx.Err()
	case <-l.wakePath:
		return nil
	case <-time.After(jitter(d)):
		return nil
	}
}

// A wake/network notification alone is not a reason to tear down streams.
// Give the old path a fresh heartbeat and one retry before reconnecting.
func (l *link) checkWake(now time.Time) {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	l.wakeGeneration++
	version := l.wakeGeneration
	verify := func(retry bool) {
		m := l.m
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.stopped || l.ctx.Err() != nil || m.links[l.peerID] != l || !l.online || version != l.wakeGeneration || !l.lastPong.Before(now) {
			return
		}
		if retry {
			select {
			case l.queue <- l.heartbeat():
			default:
			}
			return
		}
		m.log(l.name(), "网络变化后未收到回应，正在重新连接")
		l.cancel()
	}
	time.AfterFunc(1500*time.Millisecond, func() { verify(true) })
	time.AfterFunc(4500*time.Millisecond, func() { verify(false) })
}
