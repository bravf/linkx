package main

import (
	"context"
	"errors"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"strings"
	"time"
)

const dnsGrant = "public-dns-v1"

var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicDestination(ip netip.Addr, nets []binding) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return false
		}
	}
	for _, b := range nets {
		if b.Addr() == ip || b.Contains(ip) && b.Bits() > 1 {
			return false
		}
	}
	return true
}
func (s service) wildcard() bool { return s.Dynamic && strings.HasPrefix(s.Domain, "*.") }

type resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

func (g *grant) resolveName(request string, loopback bool, dns resolver) (target, error) {
	bad := errors.New("域名或解析结果未获授权")
	s := g.svc
	if !s.Dynamic || !s.valid() || !netipc.MatchName(s.Domain, request) {
		return target{}, bad
	}
	if loopback {
		return target{}, nil
	}
	if g.t.stamp == websiteGrant {
		return websiteTarget(g.ctx, request, s.Port, g.t.follow, dns, systemProxy)
	}
	if g.t.stamp != dnsGrant {
		return target{}, bad
	}
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Second)
	defer cancel()
	// Absolute name prevents a search suffix changing the approved destination.
	ips, e := dns.LookupNetIP(ctx, "ip", request+".")
	if e != nil || len(ips) == 0 || ctx.Err() != nil {
		return target{}, bad
	}
	nets := currentBindings()
	for _, ip := range ips {
		if !publicDestination(ip.Unmap(), nets) {
			return target{}, bad
		}
	}
	return routedTargets(ips, s.Port, nets)
}

// The complete answer has already passed publicDestination. Pin every
// candidate to an approved source and interleave address families.
func routedTargets(ips []netip.Addr, port int, nets []binding) (target, error) {
	var families [2][]target
	seen := map[netip.Addr]bool{}
	for _, raw := range ips {
		ip := raw.Unmap()
		if seen[ip] {
			continue
		}
		seen[ip] = true
		family := 0
		if ip.Is4() != ips[0].Unmap().Is4() {
			family = 1
		}
		if len(families[family]) >= 8 {
			continue
		}
		a := netip.AddrPortFrom(ip, uint16(port))
		if b, e := selectedSource(a, nets, true); e == nil {
			families[family] = append(families[family], target{publicName: true, endpoint: true, addr: a, source: b.Prefix, iface: b.index, stamp: sourceStamp(b)})
		}
	}
	var head *target
	tail := &head
	for i := range 8 {
		for _, group := range families {
			if i < len(group) {
				t := group[i]
				*tail = &t
				tail = &t.next
			}
		}
	}
	if head == nil {
		return target{}, errors.New("当前网络没有可用路由")
	}
	return *head, nil
}
