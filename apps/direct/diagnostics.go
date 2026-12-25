package main

import (
	"linkx.local/direct/internal/easytier"

	"time"
)

// Sent only inside an authenticated, paired control connection. No addresses,
// interface names, identifiers, free-form errors or native snapshots on wire.
type pathReport struct {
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
	d := l.diagnostic
	d.Stage, _ = l.demandStatus()
	d.Performance = l.perf.report()
	d.OnlineMS, d.DirectMS = l.onlineMS, l.directMS
	d.ActiveDirect, d.ActiveRelay = l.traffic.direct.Load(), l.traffic.relay.Load()
	if d.Stage == "direct" {
		d.Code = 0
	}

	return d
}

func (l *link) heartbeat() message {
	v := message{Kind: "ping", Stamp: time.Now().UnixMilli()}
	{
		d := l.localReport()
		v.Report = &d
	}
	return v
}

func (l *link) recordDiagnostic(d easytier.Diagnostics) {
	l.diagnostic.Diagnostics = d
}
