package main

import (
	"math/rand/v2"
	"time"
)

func jitter(d time.Duration) time.Duration { return d*4/5 + rand.N(d*2/5+1) }

func (l *link) networkChanged() {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	select {
	case l.queue <- l.heartbeat():
	default:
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
