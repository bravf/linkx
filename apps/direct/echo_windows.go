package main

import (
	"context"
	"encoding/binary"
	"golang.org/x/sys/windows"
	"unsafe"
)

var iphlp = windows.NewLazySystemDLL("iphlpapi.dll")

func echoTarget(ctx context.Context, t target) bool {
	h, _, _ := iphlp.NewProc("IcmpCreateFile").Call()
	if h == 0 || h == ^uintptr(0) {
		return false
	}
	defer iphlp.NewProc("IcmpCloseHandle").Call(h)
	var reply [64]uint64
	src := uintptr(binary.LittleEndian.Uint32(t.source.Addr().AsSlice()))
	dst := uintptr(binary.LittleEndian.Uint32(t.addr.Addr().AsSlice()))
	n, _, _ := iphlp.NewProc("IcmpSendEcho2Ex").Call(h, 0, 0, 0, src, dst, 0, 0, 0, uintptr(unsafe.Pointer(&reply[0])), unsafe.Sizeof(reply), 2000)
	return n > 0 && reply[0] == uint64(dst) && ctx.Err() == nil
}
