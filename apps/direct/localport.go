package main

import (
	"context"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"syscall"
	"time"
)

func (t routeTable) localPort(a netip.AddrPort, local []netip.Prefix) bool {
	return t.localFor(a, local, "")
}
func (t routeTable) localFor(a netip.AddrPort, local []netip.Prefix, proto string) bool {
	for _, r := range t {
		if r.scope.LocalFor(a, local, proto) {
			return true
		}
	}
	return false
}

// An unmatched port on a displaced numeric address stays on the original
// interface. This is never called as a retry for an authorized remote port.
func serveLocalPort(ctx context.Context, a netip.AddrPort, c net.Conn) {
	serveLocal(ctx, a, c, "tcp")
}
func serveLocal(ctx context.Context, a netip.AddrPort, c net.Conn, proto string) {
	index := netipc.LocalInterface(a.Addr())
	if index == 0 {
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second, Control: func(_, _ string, fd syscall.RawConn) error {
		var inner error
		if e := fd.Control(func(sock uintptr) { inner = bindInterface(sock, index, a.Addr().Is6()) }); e != nil {
			return e
		}
		return inner
	}}
	dst, e := d.DialContext(ctx, proto, a.String())
	if e != nil {
		return
	}
	defer dst.Close()
	if proto == "udp" {
		pumpPackets(ctx, netipc.Packets{Conn: c}, dst, nil)
		return
	}
	stop := context.AfterFunc(ctx, func() { dst.Close(); c.Close() })
	defer stop()
	done := make(chan struct{}, 2)
	pump := func(to, from net.Conn) {
		io.Copy(to, from)
		if w, ok := to.(interface{ CloseWrite() error }); ok {
			w.CloseWrite()
		}
		done <- struct{}{}
	}
	go pump(dst, c)
	go pump(c, dst)
	<-done
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(30 * time.Second):
	}
}
