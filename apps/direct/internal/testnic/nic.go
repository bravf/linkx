// Package testnic provides an isolated dual-stack host for packet-level tests.
// No host routes, external sockets, or system privileges are needed.
package testnic

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"linkx.local/direct/internal/netipc"
)

type Net struct {
	stack  *stack.Stack
	ep     *channel.Endpoint
	events chan tun.Event
	ctx    context.Context
	cancel context.CancelFunc
}

func New(ip netip.Addr) (tun.Device, *Net, error) {
	s := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	ep := channel.New(512, netipc.MTU, "")
	if e := s.CreateNIC(1, ep); e != nil {
		s.Close()
		return nil, nil, errors.New(e.String())
	}
	if e := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: netip.PrefixFrom(ip, 32)}, stack.AddressProperties{}); e != nil {
		s.Close()
		return nil, nil, errors.New(e.String())
	}
	if e := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv6.ProtocolNumber, AddressWithPrefix: netip.PrefixFrom(netipc.Source6(ip), 128)}, stack.AddressProperties{}); e != nil {
		s.Close()
		return nil, nil, errors.New(e.String())
	}
	s.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	s.AddRoute(tcpip.Route{Destination: header.IPv6EmptySubnet, NIC: 1})
	ctx, cancel := context.WithCancel(context.Background())
	n := &Net{s, ep, make(chan tun.Event), ctx, cancel}
	return n, n, nil
}
func (n *Net) Read(bufs [][]byte, sizes []int, off int) (int, error) {
	p := n.ep.ReadContext(n.ctx)
	if p == nil {
		return 0, io.EOF
	}
	defer p.DecRef()
	if p.Size() > len(bufs[0])-off {
		return 0, io.ErrShortBuffer
	}
	sizes[0] = 0
	for _, b := range p.AsSlices() {
		sizes[0] += copy(bufs[0][off+sizes[0]:], b)
	}
	return 1, nil
}
func (n *Net) Write(bufs [][]byte, off int) (int, error) {
	for _, b := range bufs {
		p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), b[off:]...))})
		proto := ipv4.ProtocolNumber
		if b[off]>>4 == 6 {
			proto = ipv6.ProtocolNumber
		}
		n.ep.InjectInbound(proto, p)
		p.DecRef()
	}
	return len(bufs), nil
}
func (n *Net) File() *os.File           { return nil }
func (n *Net) Name() (string, error)    { return "testnic", nil }
func (n *Net) MTU() (int, error)        { return netipc.MTU, nil }
func (n *Net) BatchSize() int           { return 1 }
func (n *Net) Events() <-chan tun.Event { return n.events }
func (n *Net) Close() error             { n.cancel(); n.stack.Close(); n.ep.Close(); close(n.events); return nil }
func (n *Net) DialContextTCPAddrPort(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
	proto := ipv4.ProtocolNumber
	if a.Addr().Is6() {
		proto = ipv6.ProtocolNumber
	}
	return gonet.DialContextTCP(ctx, n.stack, tcpip.FullAddress{NIC: 1, Addr: a.Addr(), Port: a.Port()}, proto)
}
func (n *Net) DialTCPAddrPort(a netip.AddrPort) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
	defer cancel()
	return n.DialContextTCPAddrPort(ctx, a)
}

// ListenTCP is confined to this in-memory host.
func (n *Net) ListenTCP(a netip.AddrPort) (net.Listener, error) {
	return gonet.ListenTCP(n.stack, tcpip.FullAddress{NIC: 1, Addr: a.Addr(), Port: a.Port()}, ipv4.ProtocolNumber)
}

func (n *Net) DialUDPAddrPort(a netip.AddrPort) (net.Conn, error) {
	proto := ipv4.ProtocolNumber
	if a.Addr().Is6() {
		proto = ipv6.ProtocolNumber
	}
	return gonet.DialUDP(n.stack, nil, &tcpip.FullAddress{NIC: 1, Addr: a.Addr(), Port: a.Port()}, proto)
}
