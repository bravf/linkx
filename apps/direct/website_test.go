package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hashicorp/yamux"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newSiteInput() input {
	return input{Action: "save", Kind: "website", Domain: "Example.COM.", Name: "Site", Peers: []string{"peer"}, Website: &websiteOptions{Subdomains: true, HTTPS: true, HTTP: true, System: true}}
}
func TestWebsiteRuleBoundaries(t *testing.T) {
	q := newSiteInput()
	for _, bad := range []string{"*.example.com", "com", "co.uk", "localhost", "linkx.mushayu.com", "example.internal", "127.0.0.1", "https://example.com", "example.com:443", "user@google.com", "example.com\r\n"} {
		s := q
		s.Domain = bad
		if _, e := ruleFor(s); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	s := q
	s.Port = 22
	if _, e := ruleFor(s); e == nil {
		t.Error("custom port")
	}
	s = q
	s.Website = &websiteOptions{}
	if _, e := ruleFor(s); e == nil {
		t.Error("empty site")
	}
	r, e := ruleFor(q)
	if e != nil {
		t.Fatal(e)
	}
	r.ID, _ = randomID()
	parts := r.parts()
	if len(parts) != 4 || !slices.Equal(parts, r.parts()) {
		t.Fatal(parts)
	}
	seen := map[string]bool{}
	for _, svc := range parts {
		if seen[svc.ID] || !validKey(svc.ID) || !svc.valid() || !svc.Dynamic {
			t.Fatal(svc)
		}
		seen[svc.ID] = true
		g := grant{svc: svc, t: target{stamp: websiteGrant}}
		for _, name := range []string{"example.com", "a.example.com", "notexample.com", "a.example.com.evil.test", "user@example.com", "linkx.mushayu.com"} {
			_, err := g.resolve(name, true)
			if (err == nil) != (svc.wildcard() && name == "a.example.com" || !svc.wildcard() && name == "example.com") {
				t.Fatal(svc, name, err)
			}
		}
	}
}
func TestWebsiteAtomicRevocation(t *testing.T) {
	m := &manager{path: filepath.Join(t.TempDir(), "config"), links: map[string]*link{}}
	m.cfg.Peers = []trust{{device: device{ID: "peer"}}, {device: device{ID: "other"}}}
	for _, peer := range []string{"peer", "other"} {
		l := m.newLink(false, "", "", peer)
		defer l.stop()
		l.online, l.scopes, l.domains, l.endpoints = true, true, true, true
		m.links[peer] = l
	}
	q := newSiteInput()
	if e := m.apply(q); e != nil {
		t.Fatal(e)
	}
	l := m.links["peer"]
	if len(l.grants) != 4 || len(m.links["other"].grants) != 0 {
		t.Fatal("unexpected recipients")
	}
	prior := l.grants
	q.ID = m.cfg.Rules[0].ID
	q.Website.HTTP = false
	q.Website.Subdomains = false
	if e := m.apply(q); e != nil {
		t.Fatal(e)
	}
	if len(l.grants) != 1 {
		t.Fatal(l.grants)
	}
	for id, g := range prior {
		if (g.ctx.Err() == nil) != (l.grants[id] == g) {
			t.Fatal("stale grant")
		}
	}
	for _, g := range l.grants {
		if !g.t.follow || g.svc.Port != 443 || g.svc.Domain != "example.com" {
			t.Fatal(g.svc)
		}
		if e := m.apply(input{Action: "toggle", ID: q.ID}); e != nil || g.ctx.Err() == nil || len(l.grants) != 0 {
			t.Fatal("revoke failed", e)
		}
	}
	if e := m.apply(input{Action: "remove", ID: q.ID}); e != nil || len(m.cfg.Rules) != 0 {
		t.Fatal(e)
	}
	m.cfg.Rules = make([]rule, maxRules-3)
	for i := range m.cfg.Rules {
		m.cfg.Rules[i].ID, _ = randomID()
	}
	if e := m.apply(newSiteInput()); e == nil || len(m.cfg.Rules) != maxRules-3 {
		t.Fatal("expanded limit")
	}
}
func TestWebsiteProxySelection(t *testing.T) {
	for _, tt := range []struct {
		host                   string
		port                   int
		settings, bypass, want string
	}{
		{"example.com", 443, "http=127.0.0.1:80;https=127.0.0.1:7897", "", "127.0.0.1:7897"},
		{"a.example.com", 80, "127.0.0.1:7897", "<local>;*.example.com", ""},
		{"example.com", 443, "socks=[::1]:1080", "", "[::1]:1080"},
		{"example.com", 443, "http=localhost:1234", "", ""},
	} {
		v, e := staticProxy(tt.host, tt.port, tt.settings, tt.bypass)
		if e != nil || v.address != tt.want {
			t.Fatal(v, e)
		}
	}
	for _, v := range []string{"user:pass@localhost:1234", "localhost:0", "evil\r\nHost:localhost:1234", "https://localhost:443"} {
		if _, e := staticProxy("example.com", 443, v, ""); e == nil {
			t.Error(v)
		}
	}
	good := netip.MustParseAddr("8.8.8.8")
	selected := func(string, int) (proxyRoute, error) { return proxyRoute{"http", "127.0.0.1:1"}, nil }
	for _, bad := range []string{"127.0.0.1", "10.0.1.5", "::1", "169.254.169.254", "198.19.2.3", "fd00::1"} {
		if _, e := websiteTarget(context.Background(), "example.com", 443, true, resultDNS{good, netip.MustParseAddr(bad)}, selected); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e := websiteTarget(context.Background(), "example.com", 443, true, resultDNS{good}, func(string, int) (proxyRoute, error) { return proxyRoute{}, errPAC }); !errors.Is(e, errPAC) {
		t.Fatal(e)
	}
	if _, e := websiteTarget(context.Background(), "example.com", 443, false, resultDNS{}, func(string, int) (proxyRoute, error) { t.Fatal("called system proxy"); return proxyRoute{}, nil }); e == nil {
		t.Fatal("empty DNS")
	}
}
func TestWebsiteTunnelDestination(t *testing.T) {
	for _, code := range []int{200, 407} {
		ln, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer ln.Close()
		seen := make(chan string, 1)
		go func() {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(4 * time.Second))
			req, e := http.ReadRequest(bufio.NewReader(c))
			if e != nil {
				seen <- ""
				return
			}
			seen <- req.Method + " " + req.Host
			fmt.Fprintf(c, "HTTP/1.1 %d Response\r\n\r\nhello", code)
		}()
		p := proxyRoute{"http", ln.Addr().String()}
		c, e := p.dial(context.Background(), netip.MustParseAddrPort("8.8.8.8:443"), "www.example.com")
		if code == 200 {
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(c)
			c.Close()
			if e != nil || string(b) != "hello" {
				t.Fatal(string(b), e)
			}
		} else if !errors.Is(e, errProxy) {
			t.Fatal("failed proxy was ignored")
		}
		if got := <-seen; got != "CONNECT www.example.com:443" {
			t.Fatal(got)
		}
	}
}
func TestWebsiteLive(t *testing.T) {
	if os.Getenv("LINKX_TEST_WEBSITE") != "1" {
		t.Skip("explicit website check only")
	}
	for _, host := range []string{"google.com", "www.google.com"} {
		q := newSiteInput()
		q.Domain = host
		q.Action = "probewebsite"
		b, _ := json.Marshal(q)
		v := processJSON(b)
		t.Logf("%s %s", host, v)
		if !strings.Contains(string(v), `"status":`) {
			t.Error("no website response")
		}
	}
}

// Uses two isolated managers and a framed stream. No real peer, persisted
// desktop rules, machine routes or device credentials are involved.
func TestWebsiteLivePeer(t *testing.T) {
	if os.Getenv("LINKX_TEST_WEBSITE") != "1" {
		t.Skip("explicit website check only")
	}
	a, b := &manager{path: filepath.Join(t.TempDir(), "a")}, &manager{path: filepath.Join(t.TempDir(), "b")}
	a.cfg.Peers = []trust{{device: device{ID: "b", Name: "B"}}}
	b.cfg.Peers = []trust{{device: device{ID: "a", Name: "A"}}}
	ab, ba := a.newLink(false, "", "", "b"), b.newLink(true, "", "", "a")
	defer ab.cancel()
	defer ba.cancel()
	a.links = map[string]*link{"b": ab}
	b.links = map[string]*link{"a": ba}
	for _, l := range []*link{ab, ba} {
		l.online, l.endpoints, l.domains, l.scopes = true, true, true, true
	}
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
	q := newSiteInput()
	q.Domain = "google.com"
	q.Peers = []string{"a"}
	v := b.dispatch(q)
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	select {
	case msg := <-ba.queue:
		if e := ab.receive(msg, false); e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("missing site grants")
	}
	if len(ab.remote) != 4 {
		t.Fatal("expected four grants")
	}
	for _, host := range []string{"google.com", "www.google.com"} {
		var s service
		for _, item := range ab.remote {
			if item.Port == 443 && (host == "google.com") != item.wildcard() {
				s = item
			}
		}
		s.Domain = host
		client, local := net.Pipe()
		ab.slots <- struct{}{}
		go ab.dial(ab.ctx, s, netip.AddrPort{}, local)
		client.SetDeadline(time.Now().Add(12 * time.Second))
		tc := tls.Client(client, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tc.Handshake(); err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(tc, "HEAD / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(tc), &http.Request{Method: "HEAD"})
		if err != nil {
			t.Fatal(err)
		}
		t.Log(host, resp.Status)
		resp.Body.Close()
		client.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			t.Fatal(resp.Status)
		}
	}
	if out := b.dispatch(input{Action: "remove", ID: v.Rules[0].ID}); out.Error != "" || len(ba.grants) != 0 {
		t.Fatal("revoke", out.Error)
	}
}

func TestWebsiteRemoteAliases(t *testing.T) {
	m := &manager{cfg: config{Peers: []trust{{device: device{ID: "B"}}}}, links: map[string]*link{}}
	n := &network{m: m, ready: true, ctx: context.Background()}
	m.network = n
	l := m.newLink(false, "", "", "B")
	defer l.cancel()
	m.links["B"] = l
	l.online = true
	q := newSiteInput()
	q.ID, _ = randomID()
	site, err := websiteRule(q)
	if err != nil {
		t.Fatal(err)
	}
	l.remote = site.parts()
	n.syncOriginals()
	if len(n.origins) != 4 || len(n.zones()) != 1 {
		t.Fatal(n.problems)
	}
	n.queries = map[string]time.Time{"www.example.com": time.Now()}
	for _, host := range []string{"www.example.com", "example.com"} {
		addr, err := n.alias(host, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, port := range []uint16{80, 443, 8080} {
			r := m.desired(nil).lookup(netip.AddrPortFrom(addr, port))
			if port == 8080 {
				if r.link != nil {
					t.Fatal("extra port")
				}
				continue
			}
			if r.link != l || r.scope.Name != host || r.svc.Port != int(port) {
				t.Fatal(host, port, r)
			}
		}
	}
	l.remote = nil
	n.syncOriginals()
	if len(n.origins) != 0 || len(n.zones()) != 0 || len(m.desired(nil)) != 0 {
		t.Fatal("aliases still active")
	}
}

func TestWebsiteSOCKS5(t *testing.T) {
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	done := make(chan string, 1)
	go func() {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		var greeting [3]byte
		if _, e := io.ReadFull(c, greeting[:]); e != nil || greeting != [3]byte{5, 1, 0} {
			return
		}
		c.Write([]byte{5, 0})
		var hdr [5]byte
		if _, e := io.ReadFull(c, hdr[:]); e != nil || hdr[0] != 5 || hdr[1] != 1 || hdr[3] != 3 {
			return
		}
		b := make([]byte, int(hdr[4])+2)
		if _, e := io.ReadFull(c, b); e != nil {
			return
		}
		done <- string(b)
		c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
	}()
	p := proxyRoute{"socks5", ln.Addr().String()}
	c, e := p.dial(context.Background(), netip.MustParseAddrPort("8.8.8.8:443"), "www.example.com")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if got := <-done; got != "www.example.com\x01\xbb" {
		t.Fatalf("wrong SOCKS5 target: %q", got)
	}
}

func TestRuleMetadataOnWireOnly(t *testing.T) {
	m := &manager{loopback: true}
	l := m.newLink(false, "", "", "peer")
	defer l.stop()
	l.online, l.endpoints, l.domains, l.scopes, l.packets = true, true, true, true, true
	for range 5 {
		q := newSiteInput()
		q.ID, _ = randomID()
		r, err := websiteRule(q)
		if err != nil {
			t.Fatal(err)
		}
		m.cfg.Rules = append(m.cfg.Rules, r)
	}
	id, _ := randomID()
	m.cfg.Rules = append(m.cfg.Rules, rule{service: service{ID: id, Name: "ports", IP: "192.168.1.2", Port: 8080, Protocol: "both"}, Ports: []int{8080, 8081}, Enabled: true, Peers: []string{"peer"}})
	l.syncGrants(grantSnapshot{})
	if len(l.queue) != 2 || len(l.grants) != 24 {
		t.Fatal("expected a split snapshot")
	}
	for len(l.queue) > 0 {
		b, err := json.Marshal(<-l.queue)
		var v message
		if err != nil || json.Unmarshal(b, &v) != nil || l.receive(v, false) != nil {
			t.Fatal("invalid snapshot")
		}
		if v.Kind == "services-part" && len(l.remote) != 0 {
			t.Fatal("published incomplete group")
		}
	}
	if len(l.remote) != 24 {
		t.Fatal("missing grants")
	}
	for i, s := range l.remote {
		r := m.cfg.Rules[i/4]
		if s.Group != r.ID || s.Site != (r.Website != nil) || s.ID != r.parts()[i%4].ID || l.grants[s.ID].svc != r.parts()[i%4] {
			t.Fatalf("wrong metadata or grant %d", i)
		}
	}
	bad := l.remote[0]
	bad.Group = "invalid"
	if l.receive(message{Kind: "services", Services: []service{bad}}, false) == nil || len(l.remote) != 24 {
		t.Fatal("invalid metadata replaced snapshot")
	}
	l.syncGrants(grantSnapshot{})
	if len(l.queue) != 0 {
		t.Fatal("metadata changed a live grant")
	}
}
