package main

import (
	"encoding/json"
	"linkx.local/direct/internal/easytier"
	"strings"
	"testing"
	"time"
)

func TestPathReportPrivacyAndCompatibility(t *testing.T) {
	d := candidateReport("a=candidate:1 1 udp 123 192.168.1.1 34001 typ host\r\na=candidate:2 1 udp 987 203.0.113.1 42685 typ srflx raddr 192.168.1.1 rport 34001\r\na=candidate:3 1 UDP 542 2001:db8::123 1234 typ host\r\n")
	if !d.Mapped || !d.IPv6 {
		t.Fatal(d)
	}
	if candidateReport("a=candidate:4 1 udp 1 fd01::1 1234 typ host").IPv6 {
		t.Fatal("private IPv6")
	}
	m := &manager{}
	l := m.newLink(false, "", "", "")
	defer l.cancel()
	l.diagnostic = d
	if l.heartbeat().Report != nil {
		t.Fatal("legacy heartbeat")
	}
	l.shareDiagnostic = true
	l.pathStage("starting", "")
	l.pathSince = time.Now().Add(-31 * time.Second)
	l.pathStage("stream", "")
	l.diagnostic.Diagnostics = easytier.Diagnostics{UDP: "Symmetric", Code: 5, Attempts: 9, Coordinator: "both"}
	b, _ := json.Marshal(l.heartbeat())
	if strings.Contains(string(b), "192.168") || strings.Contains(string(b), "203.0.113") || strings.Contains(string(b), "2001:db8") {
		t.Fatal("address leaked")
	}
	var v message
	if json.Unmarshal(b, &v) != nil || l.receive(v, false) != nil || l.remoteReport == nil || l.remoteReport.Seconds < 30 || l.remoteReport.UDP != "Symmetric" {
		t.Fatal("remote report not received")
	}
	v.Report.UDP = "untrusted text"
	if l.receive(v, false) != nil || l.remoteReport != nil {
		t.Fatal("invalid remote telemetry retained")
	}
	l.pathStage("starting", "")
	if l.localReport().Restarts != 1 || l.localReport().Attempts != 0 || l.localReport().Code != 0 {
		t.Fatal("stale attempt")
	}
}

func TestDiagnosticSummaryRejectsUntrustedPeerData(t *testing.T) {
	d := pathReport{Stage: "stream", Diagnostics: easytier.Diagnostics{UDP: "PortRestricted", TCP: "Symmetric", Coordinator: "both", Join: "ready"}}
	r := d
	r.UDP = "sensitive"
	if got := diagnosticSummary(d, &r); strings.Contains(got, r.UDP) || strings.Contains(got, "对端") {
		t.Fatal("untrusted text logged")
	}
	if got := diagnosticSummary(d, &d); !strings.Contains(got, "对端") || !strings.Contains(got, "双方已接入") || !strings.Contains(got, "TCP NAT Symmetric") || !strings.Contains(got, "接入完成") {
		t.Fatal(got)
	}
}

func TestStartupReport(t *testing.T) {
	m := &manager{}
	l := m.newLink(false, "", "", "")
	defer l.cancel()
	l.shareDiagnostic = true
	l.pathStage("starting", "")
	s := easytier.Startup{CoordinatorMS: 17, UDPMS: 3100, PathMS: 4541, Origin: 1}
	l.diagnostic.Startup = &s
	d := l.localReport()
	if !d.valid() || !strings.Contains(s.Summary(), "底层接入 4541 ms") {
		t.Fatal(d)
	}
	raw, _ := json.Marshal(d)
	var roundtrip pathReport
	if json.Unmarshal(raw, &roundtrip) != nil || roundtrip.Startup == nil || *roundtrip.Startup != s {
		t.Fatal("startup lost")
	}
	for _, bad := range []easytier.Startup{{Origin: 4}, {UDPMS: 86400001}} {
		d.Startup = &bad
		if d.valid() || bad.Summary() != "" {
			t.Fatal("invalid timing accepted")
		}
	}
	l.pathStage("starting", "")
	if l.localReport().Startup != nil {
		t.Fatal("stale startup milestones")
	}
}
