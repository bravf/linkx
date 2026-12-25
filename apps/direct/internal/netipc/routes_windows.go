package netipc

import (
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
	"net/netip"
)

func visitRoutes(skip map[int]bool, target netip.Addr, add func(netip.Prefix, int, netip.Addr, uint64)) {
	rows, _ := winipcfg.GetIPForwardTable2(windows.AF_UNSPEC)
	for _, r := range rows {
		idx := int(r.InterfaceIndex)
		if !skip[idx] {
			p := r.DestinationPrefix.Prefix()
			cost := uint64(r.Metric)
			if target.IsValid() {
				if !p.Contains(target) {
					continue
				}
				family := winipcfg.AddressFamily(windows.AF_INET)
				if target.Is6() {
					family = windows.AF_INET6
				}
				row, err := r.InterfaceLUID.IPInterface(family)
				if err != nil {
					continue
				}
				cost += uint64(row.Metric)
			}
			add(p, idx, r.NextHop.Addr(), cost)
		}
	}
}
