package main

import (
	"context"
	"fmt"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"testing"
	"time"
)

func reviewSetup(t *testing.T) (*manager, *network) {
	m := &manager{links: map[string]*link{}}
	n := &network{m: m, ready: true, ctx: context.Background(), controlIPs: []netip.Addr{netip.MustParseAddr("203.0.113.250")}, controlUntil: time.Now().Add(time.Hour)}
	m.network = n
	for _, id := range []string{"B", "C", "D"} {
		m.cfg.Peers = append(m.cfg.Peers, trust{device: device{ID: id}})
		l := m.newLink(false, "", "", id)
		t.Cleanup(l.cancel)
		l.online = true
		m.links[id] = l
	}
	return m, n
}
func TestReviewRank(t *testing.T) {
	m, n := reviewSetup(t)
	for i := 1; i <= 64; i++ {
		l := m.links["C"]
		if i > 48 {
			l = m.links["D"]
		}
		l.remote = append(l.remote, service{ID: fmt.Sprint(i), IP: fmt.Sprintf("203.0.113.%d", i), Endpoint: true, Port: 443})
	}
	n.syncOriginals()
	if len(n.origins) != 64 {
		t.Fatal(len(n.origins), n.problems)
	}
	b := m.links["B"]
	b.remote = []service{{ID: "top", IP: "203.0.113.1", Endpoint: true, Port: 443}}
	n.syncOriginals()
	r := m.desired(nil).lookup(netip.MustParseAddrPort("203.0.113.1:443"))
	t.Log("top=B actual=", r.link.peerID, "issue=", n.problems[entryKey{"B", "top"}])
	if r.link != b {
		t.Error("wrong source")
	}
}
func TestReviewWild(t *testing.T) {
	m, n := reviewSetup(t)
	b := m.links["B"]
	b.remote = []service{{ID: "wild", Dynamic: true, Endpoint: true, Domain: "*.example.org", Port: 443}}
	n.syncOriginals()
	if len(n.zones()) != 1 {
		t.Fatal("setup")
	}
	name := "old.example.org"
	n.queries = map[string]time.Time{name: time.Now().Add(-4 * time.Minute)}
	n.aliases = map[string]netip.Addr{name: netip.MustParseAddr("198.19.1.2")}
	for i := 1; i < 4096; i++ {
		n.aliases[fmt.Sprintf("d%d.example.org", i)] = netip.AddrFrom4([4]byte{198, 19, byte(1 + i/253), byte(2 + i%253)})
	}
	n.expireNames()
	t.Log("after expiry", len(n.aliases), "aliases", len(n.queries), "queries")
	if len(n.aliases) != 0 || len(n.retired) != 4096 {
		t.Fatal("stale aliases still allocated")
	}
	n.active = routeTable{{b, b.remote[0], netipc.Scope{Prefix: netip.PrefixFrom(n.retired[name].ip, 32), Name: name, Original: true, Wildcard: true, Port: 443}}}
	a, c := net.Pipe()
	defer c.Close()
	go func() { defer a.Close(); n.answerName(a, name) }()
	msg, err := netipc.Read(c)
	if err != nil || msg.Kind != "answer" {
		t.Error("cached name unavailable after expiry", err)
	}
}
func TestReviewPort(t *testing.T) {
	s := netipc.Scope{Prefix: netip.MustParsePrefix("203.0.113.1/32"), Port: 443, Original: true}
	a := netip.MustParseAddrPort("203.0.113.1:22")
	for _, rank := range []bool{false, true} {
		s.BeforeLocal = rank
		t.Log("before local", rank, "route", s.Parts(nil), "remote 22", s.Accept(a, nil), "local 22", s.LocalPort(a, nil))
		if len(s.Parts(nil)) == 0 || !s.LocalPort(a, nil) || s.Accept(a, nil) {
			t.Error("no path for other port")
		}
	}
}
func TestReviewDoubleReady(t *testing.T) {
	m, n := reviewSetup(t)
	for _, id := range []string{"B", "C"} {
		l := m.links[id]
		l.remote = []service{{ID: "wild" + id, Dynamic: true, Endpoint: true, Domain: "*.example.org", Port: 443}}
	}
	n.syncOriginals()
	n.activeZones = n.zones()
	name := "work.example.org"
	n.queries = map[string]time.Time{name: time.Now()}
	n.aliases = map[string]netip.Addr{name: netip.MustParseAddr("198.19.1.2")}
	n.active = m.desired(nil)
	actual := n.active.lookup(netip.MustParseAddrPort("198.19.1.2:443"))
	for _, id := range []string{"B", "C"} {
		l := m.links[id]
		r := resource{service: l.remote[0]}
		m.describeResource(l, &r, n.active)
		t.Log("device", id, "shown as", r.Original, "selected", actual.link.peerID)
		if r.Original == "ready" && actual.link != l {
			t.Error("inactive device shown as ready")
		}
	}
}
