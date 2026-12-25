package main

import (
	"time"

	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/servicequic"
)

// Sent only inside an authenticated, paired control connection. No addresses,
// interface names, identifiers, free-form errors or native snapshots on wire.
type pathReport struct {
	Frozen        bool              `json:"frozen,omitempty"`
	Inbound       *nativeTrace      `json:"inbound,omitempty"`
	Outbound      *nativeTrace      `json:"outbound,omitempty"`
	ActiveUnknown int32             `json:"activeUnknown"`
	Drops         uint32            `json:"drops,omitempty"`
	LastDrop      string            `json:"lastDrop,omitempty"`
	RecoveryMS    int64             `json:"recoveryMS,omitempty"`
	LastConnectMS int64             `json:"lastConnectMS,omitempty"`
	Startup       *easytier.Startup `json:"startup,omitempty"`

	Performance *perfReport `json:"performance,omitempty"`
	OnlineMS    int64       `json:"onlineMS,omitempty"`
	DirectMS    int64       `json:"directMS,omitempty"`

	ActiveDirect int32 `json:"activeDirect"`
	ActiveRelay  int32 `json:"activeRelay"`

	easytier.Diagnostics
	Mapped   bool   `json:"mapped"`
	IPv6     bool   `json:"ipv6"`
	Stage    string `json:"stage"`
	Seconds  uint32 `json:"seconds"`
	Restarts uint32 `json:"restarts"`
}

func (d pathReport) valid() bool {
	if !d.Inbound.valid() || !d.Outbound.valid() || d.ActiveUnknown < 0 || d.ActiveUnknown > 96 || int64(d.ActiveUnknown)+int64(d.ActiveRelay)+int64(d.ActiveDirect) > 96 {
		return false
	}
	switch d.LastDrop {
	case "", "closed", "timeout", "io":
	default:
		return false
	}
	if d.RecoveryMS < 0 || d.LastConnectMS < 0 {
		return false
	}
	if d.Startup != nil && !d.Startup.Valid() {
		return false
	}
	if d.OnlineMS < 0 || d.DirectMS < 0 || d.ActiveDirect < 0 || d.ActiveRelay < 0 || d.ActiveDirect > 96 || d.ActiveRelay > 96 {
		return false
	}
	switch d.Stage {
	case "idle", "joining", "unknown", "mixed", "relay", "direct":
		return d.Diagnostics.Valid()
	}
	return false
}

func (l *link) localReport() pathReport {
	var d pathReport
	d.Stage, _ = l.demandStatus()
	d.Drops, d.LastDrop = l.drops, l.lastDrop
	d.Performance = l.perf.report()
	d.OnlineMS, d.DirectMS = l.onlineMS, l.directMS
	d.Frozen = l.online && !l.admitting(time.Now())
	for _, n := range []*demandNetwork{l.inbound, l.outbound} {
		if n == nil || !n.current() {
			continue
		}
		// Never borrow a retired network's milestones. Prefer the access direction.
		d.Diagnostics = n.stats
		d.Startup = n.startup
		t := n.trace
		if n.mux != nil {
			t.Protocol = "tcp"
			if _, ok := n.mux.(*servicequic.Session); ok {
				t.Protocol = "quic"
			}
		}
		if n.host {
			d.Inbound = &t
		} else {
			d.Outbound = &t
		}
		switch n.route() {
		case "direct":
			d.ActiveDirect += n.active.Load()
		case "relay":
			d.ActiveRelay += n.active.Load()
		default:
			d.ActiveUnknown += n.active.Load()
		}
	}
	if d.Stage == "direct" {
		d.Code = 0
	}

	return d
}

func (l *link) heartbeat() message {
	v := message{Kind: "ping", Stamp: time.Now().UnixMilli()}
	if n := l.inbound; n != nil && n.mux != nil && n.route() == "direct" {
		v.SharedDirect = n.request
	}
	if n := l.outbound; n != nil && n.mux != nil && n.route() == "direct" {
		v.AccessDirect = n.request
	}
	{
		d := l.localReport()
		v.Report = &d
	}
	return v
}

type natSample struct {
	MS  uint32 `json:"ms"`
	UDP string `json:"udp"`
	TCP string `json:"tcp"`
}
type nativeTrace struct {
	Protocol string          `json:"protocol,omitempty"`
	DirectMS int64           `json:"directMS,omitempty"`
	Events   easytier.Events `json:"events"`
	History  []natSample     `json:"history,omitempty"`
}

func (t *nativeTrace) valid() bool {
	if t == nil {
		return true
	}
	if t.Protocol != "" && t.Protocol != "tcp" && t.Protocol != "quic" {
		return false
	}
	if t.DirectMS < 0 || len(t.History) > 8 {
		return false
	}
	for _, v := range t.History {
		if !easytier.ValidNAT(v.UDP) || !easytier.ValidNAT(v.TCP) {
			return false
		}
	}
	return true
}
func (t *nativeTrace) record(d easytier.Diagnostics, age time.Duration) {
	h := t.History
	if len(h) > 0 && h[len(h)-1].UDP == d.UDP && h[len(h)-1].TCP == d.TCP {
		return
	}
	if len(h) == 8 {
		h = h[1:]
	}
	// Published reports can be marshalled concurrently. Never mutate their arrays.
	t.History = append(h[:len(h):len(h)], natSample{uint32(min(max(0, age.Milliseconds()), 1<<32-1)), d.UDP, d.TCP})
}
