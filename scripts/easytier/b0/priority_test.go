// Overlay this test into apps/direct. It never installs a system route.
package main

import (
	"context"
	"net/netip"
	"testing"
)

func TestB0OriginalAddressPriority(t *testing.T) {
	m, n := reviewSetup(t)
	first, second := m.links["B"], m.links["C"]
	web := netip.MustParseAddrPort("192.168.250.237:8088")
	other := netip.AddrPortFrom(web.Addr(), 8087)
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.250.0/24")}
	for _, l := range []*link{first, second} {
		l.remote = []service{
			{ID: "web", IP: web.Addr().String(), Port: 8088},
			{ID: "datagrams", IP: web.Addr().String(), Port: 8088, Protocol: "udp"},
		}
		l.newDemand(false, "test")
	}
	second.remote = append(second.remote, service{ID: "other", IP: web.Addr().String(), Port: 8087})
	first.outbound.path.Store("relay")
	first.outbound.rtt.Store(130)
	second.outbound.path.Store("direct")
	second.outbound.rtt.Store(5)
	expect := func(label string, dst netip.AddrPort, proto string, want *link) route {
		t.Helper()
		r := m.desired(lan).match(dst, lan, proto)
		if r.link != want {
			t.Fatalf("%s: wrong source for %v protocol %q", label, dst, proto)
		}
		return r
	}
	m.cfg.LocalRank = 1
	expect("remote before LAN", web, "", first)
	expect("LAN before second", other, "", nil)
	if !m.desired(lan).localPort(other, lan) {
		t.Fatal("lost LAN port")
	}
	m.cfg.LocalRank = 2
	expect("other port", other, "", second)
	n.sessions = map[*routeSession]struct{}{}
	n.packetSessions = map[*routeSession]string{}
	track := func(addr netip.AddrPort, proto string, want *link) context.Context {
		ctx, cancel := context.WithCancel(n.ctx)
		t.Cleanup(cancel)
		f := &routeSession{addr, expect("initial", addr, proto, want), cancel}
		n.sessions[f] = struct{}{}
		n.packetSessions[f] = proto
		return ctx
	}
	tcp, udp, stable := track(web, "", first), track(web, "udp", first), track(other, "", second)
	for _, path := range []string{"direct", "relay", ""} {
		first.outbound.path.Store(path)
		expect("path change", web, "", first)
		expect("path change", web, "udp", first)
		n.prune(m.desired(lan), lan)
		if tcp.Err() != nil || udp.Err() != nil || stable.Err() != nil {
			t.Fatal("path change pruned a route")
		}
	}
	m.cfg.Peers[0], m.cfg.Peers[1] = m.cfg.Peers[1], m.cfg.Peers[0]
	n.prune(m.desired(lan), lan)
	if tcp.Err() == nil || udp.Err() == nil || stable.Err() != nil {
		t.Fatal("reorder must cancel only displaced flows")
	}
	expect("reorder", web, "", second)
	expect("reorder", web, "udp", second)
	second.remote = second.remote[1:]
	expect("TCP grant removed", web, "", first)
	expect("UDP unaffected", web, "udp", second)
	second.online = false
	expect("offline", web, "udp", first)
	m.cfg.LocalRank = 0
	expect("LAN first", web, "", nil)
	m.cfg.LocalRank = 2
	lan = append(lan, netip.PrefixFrom(web.Addr(), 32))
	expect("own address protected", web, "", nil)
	expect("own address protected", web, "udp", nil)
}
