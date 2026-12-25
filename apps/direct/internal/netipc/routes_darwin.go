package netipc

import (
	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
	"net"
	"net/netip"
)

func visitRoutes(skip map[int]bool, target netip.Addr, add func(netip.Prefix, int, netip.Addr, uint64)) {
	b, e := route.FetchRIB(unix.AF_UNSPEC, route.RIBTypeRoute, 0)
	if e != nil {
		return
	}
	rows, e := route.ParseRIB(route.RIBTypeRoute, b)
	if e != nil {
		return
	}
	for _, msg := range rows {
		r, ok := msg.(*route.RouteMessage)
		if !ok || skip[r.Index] || r.Flags&unix.RTF_UP == 0 || r.Flags&(unix.RTF_LLINFO|unix.RTF_WASCLONED|unix.RTF_REJECT|unix.RTF_BLACKHOLE) != 0 || len(r.Addrs) <= unix.RTAX_NETMASK {
			continue
		}
		addr := func(i int) netip.Addr {
			switch a := r.Addrs[i].(type) {
			case *route.Inet4Addr:
				return netip.AddrFrom4(a.IP)
			case *route.Inet6Addr:
				return netip.AddrFrom16(a.IP)
			}
			return netip.Addr{}
		}
		dst, mask := addr(unix.RTAX_DST), addr(unix.RTAX_NETMASK)
		if !dst.IsValid() {
			continue
		}
		bits := 0
		if r.Flags&unix.RTF_HOST != 0 {
			bits = dst.BitLen()
		} else if mask.IsValid() {
			bits, _ = net.IPMask(mask.AsSlice()).Size()
		}
		var cost uint64
		if r.Flags&unix.RTF_IFSCOPE != 0 {
			cost = 1
		}
		add(netip.PrefixFrom(dst, bits), r.Index, addr(unix.RTAX_GATEWAY), cost)
	}
}
