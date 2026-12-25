package main

import (
	"math/rand/v2"
	"time"
)

func jitter(d time.Duration) time.Duration { return d*4/5 + rand.N(d*2/5+1) }

// A network change invalidates cached path observations. Keep independent
// service sessions and reattach the seed before probing the control lease.
func (l *link) checkWake(now time.Time) {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	if !l.controlTick(now) {
		l.cancel()
		return
	}
	for _, n := range []*demandNetwork{l.inbound, l.outbound} {
		if n != nil {
			n.parked = false
			n.directSince = time.Time{}
			n.peerDirect = time.Time{}
			n.path.Store("")
		}
	}
	if l.m.bus == nil || l.m.bus.connected.Load() {
		l.probeControl()
	}
}
