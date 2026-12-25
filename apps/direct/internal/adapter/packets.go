package adapter

import (
	"context"
	"encoding/binary"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
	"io"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"slices"
	"time"
)

func (r *router) packetFlow(a netip.AddrPort, proto string) (context.Context, string, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ok, local := r.pathFor(a, proto)
	if !ok || r.packet == nil || r.ctx.Err() != nil {
		return nil, "", nil
	}
	select {
	case r.slots <- struct{}{}:
	default:
		return nil, "", nil
	}
	ctx, cancel := context.WithCancel(r.ctx)
	f := &flow{local, a, cancel}
	r.flows[f] = struct{}{}
	r.extra[f] = proto
	kind := proto
	if local {
		kind = "localUDP"
	}
	return ctx, kind, func() {
		cancel()
		r.mu.Lock()
		delete(r.flows, f)
		delete(r.extra, f)
		r.mu.Unlock()
		<-r.slots
	}
}
func (r *router) acceptPacket(req *udp.ForwarderRequest) bool {
	id := req.ID()
	if id.Remote.Addr() != r.source && id.Remote.Addr() != netipc.Source6(r.source) {
		return false
	}
	ctx, kind, release := r.packetFlow(id.Local, "udp")
	if release == nil {
		return false
	}
	var w waiter.Queue
	ep, e := req.CreateEndpoint(&w)
	if e != nil {
		release()
		return false
	}
	conn := gonet.NewUDPConn(&w, ep)
	go func() {
		defer release()
		defer conn.Close()
		channel, err := r.packet(ctx, kind, id.Local)
		if err != nil {
			return
		}
		defer channel.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close(); channel.Close() })
		defer stop()
		wire := netipc.Packets{Conn: channel}
		done := make(chan struct{}, 2)
		pump := func(dst, src net.Conn) {
			defer func() { done <- struct{}{} }()
			b := make([]byte, 65535)
			for ctx.Err() == nil {
				n, e := src.Read(b)
				if e != nil {
					return
				}
				if n > netipc.PacketMax {
					continue
				}
				channel.SetDeadline(time.Now().Add(netipc.PacketIdle))
				if _, e = dst.Write(b[:n]); e != nil {
					return
				}
			}
		}
		channel.SetDeadline(time.Now().Add(netipc.PacketIdle))
		go pump(conn, wire)
		go pump(wire, conn)
		<-done
		channel.Close()
		conn.Close()
		<-done
	}()
	return true
}
func ipSum(b []byte) uint16 {
	var n uint32
	for len(b) >= 2 {
		n += uint32(binary.BigEndian.Uint16(b))
		b = b[2:]
	}
	if len(b) > 0 {
		n += uint32(b[0]) << 8
	}
	for n>>16 != 0 {
		n = (n & 65535) + (n >> 16)
	}
	return ^uint16(n)
}

// Only unfragmented IPv4 Echo. The peer performs a fresh probe. Never
// synthesize a success merely because the LinkX control session is online.
func (r *router) echo(raw []byte) {
	if len(raw) < 28 || len(raw) > netipc.MTU || raw[0] != 0x45 || int(binary.BigEndian.Uint16(raw[2:])) != len(raw) || raw[6]&0x3f != 0 || raw[7] != 0 || raw[20] != 8 || raw[21] != 0 || ipSum(raw[:20]) != 0 || ipSum(raw[20:]) != 0 {
		return
	}
	select {
	case r.echoSlots <- struct{}{}:
	default:
		return
	}
	dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte(raw[16:20])), 1)
	ctx, kind, release := r.packetFlow(dst, "ping")
	if release == nil {
		<-r.echoSlots
		return
	}
	b := slices.Clone(raw)
	go func() {
		defer func() { <-r.echoSlots }()
		defer release()
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		c, err := r.packet(ctx, kind, dst)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		var ok [1]byte
		if _, e := io.ReadFull(c, ok[:]); e != nil || ok[0] != 1 || ctx.Err() != nil {
			return
		}
		copy(b[16:20], b[12:16])
		copy(b[12:16], dst.Addr().AsSlice())
		b[8] = 64
		b[20] = 0
		clear(b[10:12])
		clear(b[22:24])
		binary.BigEndian.PutUint16(b[10:], ipSum(b[:20]))
		binary.BigEndian.PutUint16(b[22:], ipSum(b[20:]))
		r.writeMu.Lock()
		defer r.writeMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		_, _ = r.dev.Write([][]byte{append(make([]byte, 4), b...)}, 4)
	}()
}
