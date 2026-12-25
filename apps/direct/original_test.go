package main

import (
	"context"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"testing"
)

func TestOriginalLocalRequiresFreePort(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		ln, e := net.Listen("tcp", addr)
		if e != nil {
			t.Fatal(e)
		}
		dst := ln.Addr().(*net.TCPAddr).AddrPort()
		s := service{ID: "svc", Name: "web", IP: dst.Addr().String(), Port: int(dst.Port()), Endpoint: true}
		m := manager{cfg: config{Peers: []trust{{device: device{ID: "b"}}}}}
		l := m.newLink(false, "", "", "b")
		defer l.cancel()
		m.links = map[string]*link{"b": l}
		l.online = true
		l.remote = []service{s}
		m.network = &network{ctx: context.Background(), m: &m, ready: true}
		q := input{Action: "original", Peer: "b", ID: s.ID, IP: s.IP, Port: s.Port, Name: s.Name, Enabled: true}
		if m.dispatch(q).Error == "" {
			ln.Close()
			t.Fatal("occupied loopback port accepted")
		}
		ln.Close()
		live := m.dispatch(q)
		if live.Error != "" || live.Peers[0].Services[0].Original != "ready" {
			t.Fatal("could not use original port", live.Error)
		}
		q.Enabled = false
		if off := m.dispatch(q); off.Error != "" || off.Peers[0].Services[0].Original != "" {
			t.Fatal("did not stop")
		}
		again, e := net.Listen("tcp", dst.String())
		if e != nil {
			t.Fatal(e)
		}
		again.Close()
	}
}
func TestOriginalOptInBoundToCurrentService(t *testing.T) {
	m := manager{cfg: config{Peers: []trust{{device: device{ID: "p"}}}}}
	l := m.newLink(false, "", "", "p")
	defer l.stop()
	m.links = map[string]*link{"p": l}
	l.online = true
	n := &network{m: &m, ready: true}
	m.network = n
	s := service{ID: "domain", Name: "git", Endpoint: true, Domain: "git.office.test", IP: "127.0.0.1", Port: 443}
	l.remote = []service{s}
	q := input{Action: "original", Peer: "p", ID: s.ID, IP: s.IP, Port: s.Port, Domain: s.Domain, Name: s.Name, Enabled: true}
	if err := m.apply(q); err != nil {
		t.Fatal(err)
	}
	routes := m.desired(nil)
	if len(routes) != 1 || !netipc.Alias(routes[0].scope.Prefix.Addr()) {
		t.Fatal("no alias")
	}
	if len(m.desired([]netip.Prefix{netip.MustParsePrefix("198.19.0.0/16")})) != 0 {
		t.Fatal("local address conflict")
	}
	l.remote[0].IP = "::1"
	m.refreshRoutes()
	if len(n.origins) != 0 || len(m.desired(nil)) != 0 || m.apply(q) == nil {
		t.Fatal("unapproved retarget")
	}
}
