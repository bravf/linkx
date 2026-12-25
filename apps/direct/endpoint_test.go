package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"

	"github.com/hashicorp/yamux"
	"strings"
	"testing"
	"time"
)

func TestFixedEndpointPolicy(t *testing.T) {
	for _, host := range []string{"localhost", "::1", "127.0.0.1", "203.0.113.20", "2001:db8::10", "fd00::a", "192.168.1.20"} {
		r, e := ruleFor(input{Kind: "endpoint", IP: host, Port: 443, Draft: true})
		if e != nil || !r.valid() || !r.Endpoint || r.Enabled {
			t.Fatalf("rejected endpoint %s: %v", host, e)
		}
		if _, ok := r.scope(); ok {
			t.Fatal("endpoint became a system route")
		}
		if _, ok := r.destination("10.0.0.1:123"); ok {
			t.Fatal("accepted a substituted target")
		}
		if a, ok := r.destination(""); !ok || a.Port() != 443 {
			t.Fatal("missing fixed destination")
		}
	}
	for _, host := range []string{"0.0.0.0", "::", "::ffff:127.0.0.1", "fe80::1%en0", "169.254.169.254", "198.19.1.1", "10.0.0.0/8", "*.example.com", "x@y", "224.0.0.1", "localhost:80"} {
		if _, e := ruleFor(input{Kind: "endpoint", IP: host, Port: 443, Draft: true}); e == nil {
			t.Fatal("accepted invalid endpoint", host)
		}
	}
	for _, host := range []string{"bad domain", "host:80", "bad\n", "-abc", "a..b", "a/b", "test$(id)"} {
		if validDomain(host) {
			t.Fatal("invalid domain", host)
		}
	}
	if _, e := ruleFor(input{Kind: "endpoint", IP: "127.0.0.1", Port: 0, Draft: true}); e == nil {
		t.Fatal("accepted wildcard")
	}
	if _, e := ruleFor(input{Kind: "service", IP: "127.0.0.1", Port: 80, Draft: true}); e == nil {
		t.Fatal("implicit localhost grant")
	}
}
func TestFixedLocalTarget(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		t.Run(addr, func(t *testing.T) {
			ln, e := net.Listen("tcp", addr)
			if e != nil {
				t.Fatal(e)
			}
			defer ln.Close()
			a := ln.Addr().(*net.TCPAddr)
			r, e := ruleFor(input{Kind: "endpoint", IP: a.IP.String(), Port: a.Port, Domain: "dev.example.test", Peers: []string{"client"}})
			if e != nil {
				t.Fatal(e)
			}
			original, e := bindDestination(r.service, nil)
			if e != nil {
				t.Fatal(e)
			}
			vpn := binding{netip.MustParsePrefix("10.15.2.3/32"), 17}
			after, e := bindDestination(r.service, []binding{vpn})
			if e != nil || original != after {
				t.Fatal("unrelated NIC broke endpoint")
			}
			m := manager{cfg: config{Rules: []rule{r}}}
			tgt, ok := m.target(r, m.snapshot())
			if !ok {
				t.Fatal("no local target")
			}
			g := grant{svc: r.service, t: tgt}
			destination, e := g.resolve("", false)
			if e != nil {
				t.Fatal(e)
			}
			go func() {
				c, e := ln.Accept()
				if e == nil {
					defer c.Close()
					io.WriteString(c, "ok")
				}
			}()
			conn, e := destination.dial(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			got, e := io.ReadAll(conn)
			if e != nil || string(got) != "ok" {
				t.Fatalf("%q %v", got, e)
			}
			r.Network = sourceStamp(vpn)
			if _, ok := m.target(r, m.snapshot()); ok {
				t.Fatal("wrong source accepted")
			}
		})
	}
}
func TestLegacyPeerDoesNotReceiveEndpoints(t *testing.T) {
	m := &manager{loopback: true}
	l := m.newLink(false, "", "", "peer")
	defer l.stop()
	l.online = true
	l.scopes = true
	id, _ := randomID()
	m.cfg.Rules = []rule{{service: service{ID: id, Name: "svc", Endpoint: true, IP: "127.0.0.1", Port: 3000}, Peers: []string{"peer"}, Enabled: true}}
	l.syncGrants(grantSnapshot{})
	if len(l.grants) != 0 || len(l.queue) != 0 {
		t.Fatal("sent endpoint to old client")
	}
	l.endpoints = true
	l.syncGrants(grantSnapshot{})
	if len(l.grants) != 1 || len(l.queue) != 1 {
		t.Fatal("new client missing endpoint")
	}
	if e := l.receive(message{Kind: "services-part", Services: []service{m.cfg.Rules[0].service}}, false); e != nil || len(l.remote) != 0 {
		t.Fatal("premature publish")
	}
	if e := l.receive(message{Kind: "services"}, false); e != nil || len(l.remote) != 1 {
		t.Fatal("snapshot missing")
	}
	if !strings.HasPrefix(sourceStamp(binding{netip.MustParsePrefix("10.1.1.2/24"), 1}), "route1:") {
		t.Fatal("wrong binding")
	}
}

func TestCheckTimeoutAndWithdrawal(t *testing.T) {
	m := &manager{cfg: config{Peers: []trust{{device: device{ID: "peer"}}}}}
	s := service{ID: "rule", IP: "127.0.0.1", Port: 443, Endpoint: true}
	l := m.newLink(false, "", "", "peer")
	defer l.stop()
	l.online = true
	l.remote = []service{s}
	m.links = map[string]*link{"peer": l}
	k := entryKey{l.peerID, s.ID}
	n := &network{m: m, ready: true, checks: make(map[entryKey]*serviceCheck)}
	m.network = n
	start := func() (*serviceCheck, context.Context) {
		ctx, cancel := context.WithCancel(l.ctx)
		c := &serviceCheck{l, s, cancel}
		n.checks[k] = c
		l.setCheck(s, "checking")
		return c, ctx
	}
	first, ctx := start()
	n.finishCheck(k, first)
	if ctx.Err() == nil || l.health[s].state != "interrupted" {
		t.Fatal("timeout left detection running")
	}
	second, next := start()
	n.finishCheck(k, first)
	if n.checks[k] != second || next.Err() != nil {
		t.Fatal("late completion changed another check")
	}
	m.cfg.Peers[0].NoAccess = true
	n.pruneEntries()
	if next.Err() == nil || len(n.checks) != 0 || len(l.health) != 0 {
		t.Fatal("pause left a check active")
	}
}

// Exercise real TCP on both sides of the in-memory transport, without the
// simulated network's demo response or any external service.
func TestEntryToRealTCPService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "served by B") }))
	defer srv.Close()
	a, b := &manager{path: filepath.Join(t.TempDir(), "a")}, &manager{path: filepath.Join(t.TempDir(), "b")}
	a.cfg.Peers = []trust{{device: device{ID: "b"}}}
	b.cfg.Peers = []trust{{device: device{ID: "a"}}}
	ab, ba := a.newLink(false, "", "", "b"), b.newLink(true, "", "", "a")
	defer ab.cancel()
	defer ba.cancel()
	a.links = map[string]*link{"b": ab}
	b.links = map[string]*link{"a": ba}
	ab.online, ba.online, ab.endpoints, ba.endpoints = true, true, true, true
	x, y := net.Pipe()
	var err error
	ab.mux, err = yamux.Client(x, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ab.mux.Close()
	ba.mux, err = yamux.Server(y, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ba.mux.Close()
	go ba.acceptServices(ba.mux)
	a.network = &network{ctx: ab.ctx, m: a, ready: true}
	defer func() { a.mu.Lock(); defer a.mu.Unlock(); a.network.closeEntries() }()
	v := b.dispatch(input{Action: "save", Kind: "endpoint", Name: "local web", IP: "127.0.0.1", Port: srv.Listener.Addr().(*net.TCPAddr).Port, Peers: []string{"a"}})
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	select {
	case msg := <-ba.queue:
		if err := ab.receive(msg, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("grant not advertised")
	}
	id := v.Rules[0].ID
	entry := a.dispatch(input{Action: "entry", Peer: "b", ID: id, Enabled: true})
	if entry.Error != "" {
		t.Fatal(entry.Error)
	}
	port := entry.Peers[0].Services[0].Entry
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + addr.String())
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(data) != "served by B" {
		t.Fatalf("unexpected response %q: %v", data, err)
	}
	srv.Close()
	if v := a.dispatch(input{Action: "check", Peer: "b", ID: id}); v.Error != "" {
		t.Fatal(v.Error)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if a.dispatch(input{Action: "state"}).Peers[0].Services[0].Health == "unreachable" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("closed TCP service still reported reachable")
}
