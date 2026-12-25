package main

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"
)

func TestAccessPreferenceAndDemand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices-v3.json")
	m, err := loadManager(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if !m.dispatch(input{Action: "state"}).Access.Enabled {
		t.Fatal("new install default")
	}
	if v := m.dispatch(input{Action: "network", Enabled: false}); v.Error != "" || v.Access.Enabled {
		t.Fatal("cannot disable")
	}
	m.dispatch(input{Action: "shutdown"})
	m, err = loadManager(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.dispatch(input{Action: "shutdown"})
	if m.dispatch(input{Action: "state"}).Access.Enabled {
		t.Fatal("opt out lost")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.launch = func(_ string, _ []string) error { t.Error("unexpected elevation"); return nil }
	m.cfg.Peers = []trust{{device: device{ID: "B", NoAccess: true}}}
	l := m.newLink(false, "", "", "B")
	m.links["B"] = l
	l.online = true
	l.remote = []service{{ID: "1", IP: "10.42.0.20", Port: 80}}
	m.ensureAccess()
	if m.network != nil {
		t.Fatal("disabled")
	}
	m.cfg.RemoteOff = false
	m.ensureAccess()
	if m.network != nil {
		t.Fatal("noAccess")
	}
	m.cfg.Peers[0].NoAccess = false
	l.remote = nil
	m.ensureAccess()
	if m.network != nil {
		t.Fatal("outgoing-only")
	}
}

func TestAutoGrantLifecycle(t *testing.T) {
	m := &manager{cfg: config{Peers: []trust{{device: device{ID: "B"}}}}, links: map[string]*link{}}
	n := &network{m: m, ready: true, ctx: context.Background(), controlIPs: []netip.Addr{netip.MustParseAddr("203.0.113.2")}, controlUntil: time.Now().Add(time.Hour)}
	m.network = n
	l := m.newLink(false, "", "", "B")
	defer l.cancel()
	m.links["B"] = l
	l.online = true
	l.remote = []service{
		{ID: "exact", Endpoint: true, IP: "127.0.0.1", Domain: "work.example.com", Port: 443},
		{ID: "wild", Endpoint: true, Dynamic: true, Domain: "*.example.org", Port: 8443},
		{ID: "ip", Endpoint: true, IP: "203.0.113.1", Port: 80},
		{ID: "reserved", Endpoint: true, IP: "203.0.113.2", Port: 443},
	}
	n.syncOriginals()
	if len(n.origins) != 3 || len(n.zones()) != 1 || n.problems[entryKey{"B", "reserved"}] == "" {
		t.Fatalf("automatic mapping: %v", n.problems)
	}
	m.cfg.Peers[0].NoAccess = true
	m.refreshRoutes()
	n.syncOriginals()
	if len(n.origins) > 0 || len(n.zones()) > 0 {
		t.Fatal("kept revoked grants")
	}
	m.cfg.Peers[0].NoAccess = false
	n.syncOriginals()
	if len(n.origins) != 3 {
		t.Fatal("reconnect")
	}
	l.remote = l.remote[:1]
	n.syncOriginals()
	if len(n.origins) != 1 || len(n.zones()) > 0 {
		t.Fatal("removed service still mapped")
	}
	l.remote[0].Domain = "new.example.com"
	n.syncOriginals()
	if r := n.origins[entryKey{"B", "exact"}]; r.scope.Name != "new.example.com" {
		t.Fatal("stale service")
	}
	l.cancel()
	n.syncOriginals()
	if len(n.origins) > 0 {
		t.Fatal("disconnected")
	}
}
