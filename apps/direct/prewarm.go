package main

import (
	"strconv"
	"time"
)

// Owned by the authenticated control link. The helper's regular route
// acknowledgement drives both initial admission and the single retry.
type prewarmState struct {
	attempts int
	retryAt  time.Time
	yielded  bool
}

// Use the same effective routes, installed listeners and DNS ownership as
// real access. Never open a service or generate a DNS query to warm a path.
func (n *network) warmService(l *link, only string) (service, bool) {
	if n == nil || !n.ready || n.m.network != n || n.m.cfg.RemoteOff {
		return service{}, false
	}
	for _, r := range n.active {
		if r.link == l && (only == "" || only == r.svc.ID) && n.m.receiving(l, r.svc) {
			return r.svc, true
		}
	}
	for _, s := range l.remote {
		if only != "" && only != s.ID {
			continue
		}
		k := entryKey{l.peerID, s.ID}
		if e := n.entries[k]; e != nil && e.l == l && e.svc == s && n.m.receiving(l, s) {
			return s, true
		}
		if o, ok := n.origins[k]; ok && o.link == l && o.svc == s && s.wildcard() && n.m.receiving(l, s) {
			if state, _ := n.wildcardStatus(o); state == "ready" {
				return s, true
			}
		}
	}
	return service{}, false
}

// Called under manager.mu after the helper confirms the current routes.
// Admission still uses the same directional slots as an on-demand visit.
func (n *network) prewarm(now time.Time) {
	m := n.m
	if m.stopped || m.network != n || !n.ready || m.cfg.RemoteOff {
		return
	}
	for _, p := range m.cfg.Peers {
		l := m.links[p.ID]
		if l == nil || l.sessionKeys == nil || !l.admitting(now) || l.ctx.Err() != nil {
			continue
		}
		s, ok := n.warmService(l, "")
		d := l.outbound
		if !ok {
			if d != nil && d.refs == 0 && (d.mux == nil || d.mux.NumStreams() == 0) {
				d.retire(true)
			}
			if !l.prewarm.yielded {
				l.prewarm = prewarmState{}
			}
			continue
		}
		w := &l.prewarm
		if d != nil || w.yielded || w.attempts >= 2 || now.Before(w.retryAt) || !l.canUse(s.ID, s.Generation) {
			continue
		}
		w.attempts++
		d, err := l.requestNetwork(s.ID, s.Generation)
		if err != nil {
			w.retryAt = now.Add(15 * time.Second)
			continue
		}
		d.warm = true
		m.log(l.name(), "正在提前准备服务网络")
		// Bound the wait even when the peer never replies to wake-v1.
		time.AfterFunc(admissionWait+networkSetup, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if d.current() && d.warm && !d.established && d.refs == 0 {
				d.retire(true)
			}
		})
	}
}

func (l *link) requestNetwork(id string, gen uint64) (*demandNetwork, error) {
	request, e := randomID()
	if e != nil {
		return nil, e
	}
	n := l.newDemand(false, request)
	n.serviceID, n.generation = id, gen
	l.send(message{Kind: "wake-v1", QUIC: true, ID: request, Key: id, Name: strconv.FormatUint(gen, 10)})
	return n, nil
}
