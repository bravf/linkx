package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"linkx.local/direct/internal/netipc"
)

func parseShare(kind, ip string, port int) (netipc.Scope, error) {
	sc, err := netipc.ParseScope(ip, port)
	if err != nil {
		return netipc.Scope{}, err
	}
	switch kind {
	case "", "service":
		if port != 0 && sc.Prefix.Bits() == 32 {
			return sc, nil
		}
	case "host":
		if port == 0 && sc.Prefix.Bits() == 32 {
			return sc, nil
		}
	case "subnet":
		if port == 0 && sc.Prefix.Bits() < 32 {
			return sc, nil
		}
	}
	return netipc.Scope{}, errors.New("请检查共享类型、地址范围和 TCP 端口")
}

func linkxSource(a netip.Addr) bool {
	if !a.Is4() {
		return netipc.Source6Range.Contains(a)
	}
	b := a.As4()
	return b[0] == 198 && b[1] == 19 && b[3] == 1
}

// Only interface metadata is used here. No scan or speculative service connection.
func currentBindings() []binding {
	list, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []binding
	for _, i := range list {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		ips, err := i.Addrs()
		if err != nil {
			return nil
		}
		for _, a := range ips {
			p, e := netip.ParsePrefix(a.String())
			if e == nil && (p.Addr().Is4() || p.Addr().Is6() && p.Addr().IsGlobalUnicast()) && !linkxSource(p.Addr()) && !p.Addr().IsLinkLocalUnicast() {
				out = append(out, binding{p, i.Index})
			}
		}
	}
	return out
}
func networkStamp(nets []binding) string {
	if len(nets) == 0 {
		return ""
	}
	parts := make([]string, 0, len(nets))
	for _, b := range nets {
		if !b.Addr().Is4() {
			continue
		}
		parts = append(parts, fmt.Sprintf("%d/%s", b.index, b.Prefix))
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Sort(parts)
	return fmt.Sprintf("v4-%x", sha256.Sum256([]byte(strings.Join(parts, ","))))
}
func usableHost(ip netip.Addr, nets []binding) bool {
	if !ip.Is4() || !ip.IsPrivate() {
		return false
	}
	for _, b := range nets {
		if b.Addr() == ip {
			return false
		}
		if b.Bits() <= 30 && b.Contains(ip) {
			if _, err := selectTarget(ip.String(), 1, []binding{b}); err != nil {
				return false
			}
		}
	}
	return true
}

// A rule with a port is always fixed. Broader grants require an explicit
// destination inside the grant on every new data channel.
func (s service) destination(request string) (netip.AddrPort, bool) {
	if s.Endpoint {
		a, ok := fixedAddress(s.IP, s.Port)
		return a, ok && request == ""
	}
	sc, ok := s.scope()
	if !ok {
		return netip.AddrPort{}, false
	}
	if sc.Port != 0 {
		return netip.AddrPortFrom(sc.Prefix.Addr(), sc.Port), request == ""
	}
	a, err := netip.ParseAddrPort(request)
	return a, err == nil && sc.Matches(a)
}
func (g *grant) resolve(request string, loopback bool) (target, error) {
	if g.svc.Dynamic {
		return g.resolveName(request, loopback, net.DefaultResolver)
	}
	a, ok := g.svc.destination(request)
	bad := errors.New("目标未获授权或本机网络已变更")
	if !ok {
		return target{}, bad
	}
	if loopback {
		if g.svc.Protocol == "udp" && g.t.addr.Addr().IsLoopback() {
			return g.t, nil
		}
		return target{}, nil
	}
	if strings.HasPrefix(g.t.stamp, "route1:") {
		b, e := selectedSource(a, currentBindings(), g.svc.Endpoint)
		if e != nil || sourceStamp(b) != g.t.stamp {
			return target{}, bad
		}
		t := g.t
		t.addr = a
		return t, nil
	}
	if g.t.stamp == "" {
		if g.t.addr != a || !g.t.unchanged() {
			return target{}, bad
		}
		return g.t, nil
	}
	nets := currentBindings()
	if networkStamp(nets) != g.t.stamp || !usableHost(a.Addr(), nets) {
		return target{}, bad
	}
	// Connecting a UDP socket without writing only asks the OS for its selected
	// source. The actual service connection is TCP and follows the system route.
	sock, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(a))
	if err != nil {
		return target{}, err
	}
	src := sock.LocalAddr().(*net.UDPAddr).AddrPort().Addr()
	sock.Close()
	for _, b := range nets {
		if b.Addr() == src && !linkxSource(src) {
			return target{addr: a, source: b.Prefix, iface: b.index, stamp: g.t.stamp}, nil
		}
	}
	return target{}, bad
}
