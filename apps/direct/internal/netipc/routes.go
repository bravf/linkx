package netipc

import (
	"net"
	"net/netip"
)

func linkInterfaces(ifs []net.Interface) map[int]bool {
	skip := map[int]bool{}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			skip[i.Index] = true
			continue
		}
		ips, _ := i.Addrs()
		for _, a := range ips {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := p.Addr()
			if Source6Range.Contains(ip) || ip.Is4() && ip.As4()[0] == 198 && ip.As4()[1] == 19 && ip.As4()[3] == 1 && p.Bits() == 32 {
				skip[i.Index] = true
			}
		}
	}
	return skip
}
func systemNetworks(ifs []net.Interface) []netip.Prefix {
	var out []netip.Prefix
	visitRoutes(linkInterfaces(ifs), netip.Addr{}, func(p netip.Prefix, index int, gateway netip.Addr, _ uint64) {
		if gateway.IsGlobalUnicast() {
			out = append(out, netip.PrefixFrom(gateway, gateway.BitLen()))
		}
		if p.IsValid() && p.Bits() > 0 {
			out = append(out, p.Masked())
		}
	})
	return out
}

// A host route captures both protocols. Unmatched numeric TCP and UDP
// destinations stay on the receiving machine.
func (s Scope) LocalPort(a netip.AddrPort, local []netip.Prefix) bool {
	return s.LocalFor(a, local, "")
}
func (s Scope) LocalFor(a netip.AddrPort, local []netip.Prefix, proto string) bool {
	if !s.Valid() || (s.Protocol == proto && (s.Port == 0 || s.Port == a.Port())) || a.Port() == 0 || s.Name != "" || !s.Prefix.Contains(a.Addr()) {
		return false
	}
	return s.Accept(netip.AddrPortFrom(a.Addr(), max(1, s.Port)), local)
}
func LocalInterface(ip netip.Addr) int {
	ifs, err := net.Interfaces()
	if err != nil {
		return 0
	}
	return selectInterface(ip, linkInterfaces(ifs), visitRoutes)
}

type routeVisitor func(map[int]bool, netip.Addr, func(netip.Prefix, int, netip.Addr, uint64))

func selectInterface(ip netip.Addr, skip map[int]bool, visit routeVisitor) int {
	best, index := -1, 0
	var cost uint64
	visit(skip, ip, func(p netip.Prefix, id int, _ netip.Addr, metric uint64) {
		if id > 0 && !skip[id] && p.Contains(ip) && (p.Bits() > best || p.Bits() == best && metric < cost) {
			best, index, cost = p.Bits(), id, metric
		}
	})
	if best >= ip.BitLen() {
		return 0
	}
	return index
}
