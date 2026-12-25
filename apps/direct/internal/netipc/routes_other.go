//go:build !windows && !darwin

package netipc

import "net/netip"

func visitRoutes(map[int]bool, netip.Addr, func(netip.Prefix, int, netip.Addr, uint64)) {}
