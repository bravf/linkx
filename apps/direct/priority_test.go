package main

import (
	"context"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalRankAndPortSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings")
	a := &manager{loopback: true, path: path, links: map[string]*link{}}
	a.cfg.Self.ID, _ = randomID()
	for _, id := range []string{"B", "C"} {
		a.cfg.Peers = append(a.cfg.Peers, trust{device: device{ID: id, Paused: false}})
		l := a.newLink(false, "", "", id)
		defer l.cancel()
		a.links[id] = l
		l.online = true
		l.remote = []service{{ID: "web", IP: "192.168.1.101", Port: 8080}}
	}
	a.links["C"].remote = append(a.links["C"].remote, service{ID: "other", IP: "192.168.1.101", Port: 8888})
	local := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("192.168.1.9/32")}
	web := netip.MustParseAddrPort("192.168.1.101:8080")
	other := netip.MustParseAddrPort("192.168.1.101:8888")
	if len(a.desired(local)) != 0 {
		t.Fatal("local must start first")
	}
	order := func(ids ...string) {
		t.Helper()
		if e := a.apply(input{Action: "order", Peers: ids}); e != nil {
			t.Fatal(e)
		}
	}
	order("B", a.cfg.Self.ID, "C")
	routes := a.desired(local)
	if routes.lookupAt(web, local).link != a.links["B"] || routes.lookupAt(other, local).link != nil || !routes.localPort(other, local) {
		t.Fatal("B > local > C selected wrong TCP source")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := network{sessions: map[*routeSession]struct{}{&routeSession{web, routes[0], cancel}: {}}}
	order("C", "B", a.cfg.Self.ID)
	n.prune(a.desired(local), local)
	if ctx.Err() == nil || a.desired(local).lookupAt(other, local).link != a.links["C"] {
		t.Fatal("live session not revoked on reorder")
	}
	if a.apply(input{Action: "order", Peers: []string{"C", "C", a.cfg.Self.ID}}) == nil || a.cfg.LocalRank != 2 {
		t.Fatal("accepted invalid order")
	}
	a.links["C"].online = false
	if a.desired(local).lookupAt(web, local).link != a.links["B"] {
		t.Fatal("offline peer not skipped")
	}
	reloaded, e := loadManager(path, true)
	if e != nil {
		t.Fatal(e)
	}
	defer reloaded.dispatch(input{Action: "shutdown"})
	if reloaded.cfg.LocalRank != 2 || reloaded.cfg.Peers[0].ID != "C" {
		t.Fatal("order not saved")
	}
	if v := reloaded.dispatch(input{Action: "forget", ID: "C"}); v.Error != "" || v.LocalRank != 1 {
		t.Fatal("local slot changed relative to remaining peer")
	}
}
func TestProtectedIPAndOverlappingSubnet(t *testing.T) {
	s, _ := netipc.ParseScope("192.168.0.0/16", 0)
	s.BeforeLocal = true
	local := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24"), netip.MustParsePrefix("192.168.1.9/32"), netip.MustParsePrefix("192.168.2.0/24")}
	parts := s.Parts(local)
	for _, p := range parts {
		if p.Contains(local[1].Addr()) || p.Overlaps(local[2]) && p.Bits() <= 24 {
			t.Fatal("overrode own IP or failed to displace LAN", p)
		}
	}
	if s.Accept(netip.MustParseAddrPort("192.168.1.9:80"), local) {
		t.Fatal("overrode own IP")
	}
	for _, ip := range []string{"192.168.1.101", "192.168.2.101", "192.168.5.1"} {
		hits := 0
		for _, p := range parts {
			if p.Contains(netip.MustParseAddr(ip)) {
				hits++
			}
		}
		if hits != 1 {
			t.Fatal("wrong partition", ip, hits)
		}
	}
}

type resultDNS []netip.Addr

func (d resultDNS) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) { return d, nil }
func TestDomainOrderAndAuthorization(t *testing.T) {
	for _, bad := range []string{"*.com", "*.co.uk", "*.*.example.com", "*.github.io", "*.mushayu.com", "linkx.mushayu.com", "*.local", "x.com:443", "https://x.com", "*google.com", "127.0.0.1"} {
		if netipc.ValidPattern(bad) {
			t.Fatal("bad pattern", bad)
		}
	}
	for _, name := range []string{"google.com", "evilgoogle.com", "google.com.other.net", "x.com", "www.google.com:80"} {
		if netipc.MatchName("*.google.com", name) {
			t.Fatal("escaped", name)
		}
	}
	if !netipc.MatchName("*.google.com", "a.b.google.com") {
		t.Fatal("subdomain rejected")
	}
	a := &manager{cfg: config{Peers: []trust{{device: device{ID: "B"}}, {device: device{ID: "C"}}}}, links: map[string]*link{}}
	n := &network{m: a, ready: true}
	a.network = n
	for i, domain := range []string{"*.Google.com.", "www.google.com"} {
		id := a.cfg.Peers[i].ID
		l := a.newLink(false, "", "", id)
		defer l.cancel()
		a.links[id] = l
		l.online = true
		r, e := ruleFor(input{Kind: "domain", Name: "web", ID: id, Domain: domain, Port: 443, Peers: []string{"A"}})
		if e != nil {
			t.Fatal(e)
		}
		l.remote = []service{r.service}
		if i == 0 && len(a.desired(nil)) != 0 {
			t.Fatal("receiver did not confirm")
		}
		if e := a.apply(input{Action: "original", Enabled: true, Name: "web", Domain: r.Domain, Port: 443, Peer: id, ID: id}); e != nil {
			t.Fatal(e)
		}
	}
	get := func(name string) *link {
		for _, r := range a.desired(nil) {
			if r.scope.Name == name {
				return r.link
			}
		}
		return nil
	}
	if get("www.google.com") != a.links["B"] || get("x.com") != nil {
		t.Fatal("B expected for Google, local expected for x.com")
	}
	a.cfg.Peers[0], a.cfg.Peers[1] = a.cfg.Peers[1], a.cfg.Peers[0]
	if get("www.google.com") != a.links["C"] {
		t.Fatal("exact vs wildcard did not follow peer order")
	}
	a.cfg.Peers[0].NoAccess = true
	a.refreshRoutes()
	if get("www.google.com") != nil {
		t.Fatal("stale exact alias")
	}
	n.queries = map[string]time.Time{"www.google.com": time.Now()}
	if get("www.google.com") != a.links["B"] {
		t.Fatal("missing wildcard")
	}
	g := grant{svc: a.links["B"].remote[0], t: target{stamp: dnsGrant}, ctx: context.Background()}
	for _, ip := range []string{"127.0.0.1", "10.0.0.3", "::1", "169.254.169.254", "100.64.0.3", "198.19.3.4", "::ffff:192.168.0.2", "fd00::1", "64:ff9b::a00:1"} {
		if _, e := g.resolveName("www.google.com", false, resultDNS{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr(ip)}); e == nil {
			t.Fatal("mixed DNS opened a nonpublic address", ip)
		}
	}
	if _, e := g.resolve("x.com", true); e == nil {
		t.Fatal("arbitrary name accepted")
	}
	if _, e := g.resolve("www.google.com", true); e != nil {
		t.Fatal(e)
	}
	if _, _, ok := parseStream(streamPrefix + strings.Repeat("A", 32) + "/" + strings.Repeat("a", 60) + ".google.com"); !ok {
		t.Fatal("long domain rejected")
	}
}
