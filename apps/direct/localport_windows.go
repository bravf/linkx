package main

import (
	"golang.org/x/sys/windows"
	"math/bits"
)

func bindInterface(fd uintptr, index int, ipv6 bool) error {
	// IPV6_UNICAST_IF takes a host-order index; IP_UNICAST_IF takes network order.
	const unicastIF = 31
	if ipv6 {
		return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, unicastIF, index)
	}
	return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, unicastIF, int(bits.ReverseBytes32(uint32(index))))
}
