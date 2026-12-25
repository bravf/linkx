package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// Local journal hint only. Never use names, addresses or prior authorization
// for admission. A changed pairing or service must match the current routes.
func recentTag(peer, service string) string {
	sum := sha256.Sum256([]byte(peer + "/" + service))
	return hex.EncodeToString(sum[:16])
}

// Called with manager.mu held after the helper acknowledges the selected
// routes. At most one speculative network, once per control session. No
// application stream, target connection, health check or activity is created.
func (n *network) prewarm(now time.Time) {
	m := n.m
	if m.stopped || m.network != n || !n.ready || m.cfg.RemoteOff || len(m.joinSlots) > 0 {
		return
	}
	var recent string
	for _, r := range m.logs {
		if r.Recent == "" {
			continue
		}
		if r.At > now.Unix() || now.Unix()-r.At > 86400 {
			return
		}
		recent = r.Recent
		break
	}
	if recent == "" {
		return
	}
	for _, l := range m.links {
		if l.outbound != nil {
			return
		}
	}
	for _, r := range n.active {
		l, s := r.link, r.svc
		if l == nil || l.warmTried || l.sessionKeys == nil || recentTag(l.peerID, s.ID) != recent || !m.receiving(l, s) || !l.canUse(s.ID, s.Generation) {
			continue
		}
		d, e := l.requestNetwork(s.ID, s.Generation)
		if e != nil {
			return
		}
		d.warm = true
		m.log(l.name(), "正在提前准备最近使用的网络")
		// A silent peer must not leave the speculative request stuck.
		time.AfterFunc(admissionWait+networkSetup, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if d.current() && d.warm && !d.established && d.refs == 0 {
				d.retire(true)
			}
		})
		return
	}
}

func (l *link) requestNetwork(id string, gen uint64) (*demandNetwork, error) {
	request, e := randomID()
	if e != nil {
		return nil, e
	}
	n := l.newDemand(false, request)
	l.send(message{Kind: "wake-v1", QUIC: true, ID: request, Key: id, Name: strconv.FormatUint(gen, 10)})
	return n, nil
}
