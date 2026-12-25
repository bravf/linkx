package main

import (
	"bufio"
	"context"
	"linkx.local/direct/internal/netipc"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScopesAndBounds(t *testing.T) {
	for _, tc := range []struct {
		kind, text, want string
		port             int
	}{
		{"host", "192.168.0.139/32", "192.168.0.139", 0},
		{"subnet", "192.168.0.*", "192.168.0.0/24", 0},
		{"subnet", "192.168.*.*", "192.168.0.0/16", 0},
		{"subnet", "10.*.*.*", "10.0.0.0/8", 0},
		{"subnet", "172.16.0.0/12", "172.16.0.0/12", 0},
		{"subnet", "172.20.1.128/25", "172.20.1.128/25", 0},
		{"service", "10.1.2.3", "10.1.2.3", 65535},
	} {
		s, e := parseShare(tc.kind, tc.text, tc.port)
		if e != nil || s.IP() != tc.want {
			t.Fatalf("%s: %v %v", tc.text, s, e)
		}
	}
	for _, text := range []string{"", "0.0.0.0/0", "10.1.1.2/24", "10.1.*.2", "192.*.*.*", "172.*.*.*", "172.0.0.0/8", "192.168.0.0/15", "10.0.0.0/7", "10.0.0.1", "127.0.0.*", "169.254.*.*", "8.8.8.*", "fd00::/8", "::ffff:10.0.0.1", "10.0.0.0/33", "10.0.0.1:80"} {
		if _, e := parseShare("subnet", text, 0); e == nil {
			t.Fatal("invalid range", text)
		}
	}
	if _, e := parseShare("service", "10.1.1.1", 0); e == nil {
		t.Fatal("silent widening")
	}
	if _, e := parseShare("host", "10.1.1.*", 0); e == nil {
		t.Fatal("host became subnet")
	}
	for _, tc := range []struct {
		ip   string
		port int
		dst  string
		ok   bool
	}{
		{"10.1.2.3", 80, "", true}, {"10.1.2.3", 80, "10.1.2.3:81", false},
		{"10.1.2.3", 0, "10.1.2.3:22", true}, {"10.1.2.3", 0, "10.1.2.4:22", false},
		{"10.1.2.0/24", 0, "10.1.2.90:443", true}, {"10.1.2.0/24", 0, "10.1.3.90:22", false},
		{"10.1.2.0/24", 0, "10.1.2.4:0", false}, {"10.1.2.0/24", 0, "", false},
		{"10.1.2.0/24", 0, "127.0.0.1:80", false}, {"10.1.2.0/24", 0, "example.com:443", false},
	} {
		s := service{IP: tc.ip, Port: tc.port}
		if _, ok := s.destination(tc.dst); ok != tc.ok {
			t.Fatal(tc)
		}
	}
}
func TestPrivateRangeExcludesLocal(t *testing.T) {
	p := netip.MustParsePrefix("10.0.0.0/8")
	local := []netip.Prefix{netip.MustParsePrefix("10.1.0.10/16"), netip.MustParsePrefix("10.3.2.4/24")}
	parts := netipc.Outside(p, local)
	count := 0
	for i, v := range parts {
		if !p.Contains(v.Addr()) || v != v.Masked() {
			t.Fatal("route escaped grant")
		}
		for _, l := range append(local, parts[:i]...) {
			if v.Overlaps(l) {
				t.Fatal("overlap")
			}
		}
		count += 1 << (32 - v.Bits())
	}
	if count != 1<<24-1<<16-256 || len(parts) > 24 {
		t.Fatalf("incorrect split %d %v", count, parts)
	}
}
func TestDraftAndScopePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	m, e := loadManager(path, false)
	if e != nil {
		t.Fatal(e)
	}
	v := m.dispatch(input{Action: "save", Name: "stored", Kind: "subnet", IP: "10.77.*.*", Draft: true})
	if v.Error != "" || len(v.Rules) != 1 || v.Rules[0].IP != "10.77.0.0/16" || v.Rules[0].Enabled {
		t.Fatalf("draft %v", v.Error)
	}
	id := v.Rules[0].ID
	if m.dispatch(input{Action: "toggle", ID: id, Enabled: true}).Error == "" {
		t.Fatal("granted without peer")
	}
	m.dispatch(input{Action: "shutdown"})
	m, e = loadManager(path, false)
	if e != nil {
		t.Fatal(e)
	}
	defer m.dispatch(input{Action: "shutdown"})
	if len(m.cfg.Rules) != 1 || m.cfg.Rules[0].ID != id || m.cfg.Rules[0].Enabled {
		t.Fatal("draft changed")
	}
}
func TestApprovedHTTP(t *testing.T) {
	selected := os.Getenv("LINKX_APPROVED_HTTP")
	if selected == "" {
		t.Skip("requires authorized endpoint")
	}
	dst, err := netip.ParseAddrPort(selected)
	if err != nil {
		t.Fatal(err)
	}
	svc := service{IP: dst.Addr().String(), Port: int(dst.Port())}
	bound, err := bindDestination(svc, currentBindings())
	if err != nil {
		t.Fatal(err)
	}
	// Upgrade a synthetic 0.5 rule. Only the rule whose original network
	// still matches may move to the per-destination binding.
	original := rule{service: svc, Network: networkStamp(currentBindings()), Peers: []string{"allowed"}, Enabled: true}
	stale := original
	stale.Network = "v4-stale"
	m := manager{cfg: config{Rules: []rule{original, stale}}}
	m.upgradeBindings()
	r := m.cfg.Rules[0]
	if r.Network != bound.stamp || !r.Enabled || len(r.Peers) != 1 || r.Peers[0] != "allowed" || r.service != svc || m.cfg.Rules[1].Network != "v4-stale" {
		t.Fatal("unexpected migration of the legacy grants")
	}
	snap := m.snapshot()
	selectedTarget, ok := m.target(r, snap)
	if !ok || selectedTarget != bound {
		t.Fatal("current legacy grant did not migrate")
	}
	if _, ok := m.target(m.cfg.Rules[1], snap); ok {
		t.Fatal("stale grant reactivated")
	}
	g := grant{svc: svc, t: selectedTarget}
	target, e := g.resolve("", false)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := target.dial(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	req, e := http.NewRequest("HEAD", "http://"+selected+"/", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = req.Write(conn); e != nil {
		t.Fatal(e)
	}
	res, e := http.ReadResponse(bufio.NewReader(conn), req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	t.Logf("HTTP %d", res.StatusCode)
	if res.StatusCode != 200 {
		t.Fatal("unexpected status")
	}
}
