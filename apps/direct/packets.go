package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"syscall"
	"time"
)

type packetPair struct{ easytier.PacketFactory }

// Takes ownership of the manager lock from handle. Both the helper's current
// route and the desired snapshot must agree before admitting a new flow.
func (n *network) handlePacket(c net.Conn, kind, proto string, a netip.AddrPort, local []netip.Prefix) {
	m := n.m
	active, wanted := n.active, m.desired(local)
	r := active.match(a, local, proto)
	here := kind == "localUDP"
	if !a.IsValid() || a.Port() == 0 || r != wanted.match(a, local, proto) || here != (r.link == nil) ||
		here && (!active.localFor(a, local, proto) || !wanted.localFor(a, local, proto)) || proto == "ping" && a.Port() != 1 {
		m.mu.Unlock()
		return
	}
	if !here {
		select {
		case r.link.slots <- struct{}{}:
		default:
			m.mu.Unlock()
			return
		}
	}
	ctx, cancel := context.WithCancel(n.ctx)
	f := &routeSession{a, r, cancel}
	if n.packetSessions == nil {
		n.packetSessions = map[*routeSession]string{}
	}
	n.packetSessions[f] = proto
	n.sessions[f] = struct{}{}
	m.mu.Unlock()
	defer func() { cancel(); m.mu.Lock(); delete(n.sessions, f); delete(n.packetSessions, f); m.mu.Unlock() }()
	if here {
		serveLocal(ctx, a, c, proto)
		return
	}
	stop := context.AfterFunc(r.link.ctx, cancel)
	defer stop()
	svc := r.svc
	if svc.wildcard() {
		svc.Domain = r.scope.Name
	}
	r.link.dial(ctx, svc, a, c)
}

// A control stream over the authenticated transport owns each mapping. Use
// native datagrams only if both ends accepted the dedicated virtual socket.
// A fresh destination tag prevents dispatch to a recycled virtual port.
type packetWire struct {
	channel
	sock                easytier.PacketSocket
	remote              uint16
	receiveTag, sendTag [16]byte
}

func (l *link) packetHandshake(c channel, client bool) (*packetWire, error) {
	d := time.Now().Add(5 * time.Second)
	c.SetReadDeadline(d)
	c.SetWriteDeadline(d)
	defer c.SetReadDeadline(time.Time{})
	defer c.SetWriteDeadline(time.Time{})
	w := &packetWire{channel: c}
	var mine, other [19]byte
	mine[0] = 27
	offer := func() {
		if f := l.packetPair.Load(); f != nil && !onRelay(c) && l.preferred.Load() != nil {
			if socket, e := f.OpenPacket(); e == nil {
				w.sock = socket
				binary.BigEndian.PutUint16(mine[1:], socket.Port())
				rand.Read(w.receiveTag[:])
				copy(mine[3:], w.receiveTag[:])
			}
		}
	}
	read := func() error {
		n, e := c.Read(other[:])
		if e != nil {
			return e
		}
		if n != len(other) || other[0] != 27 {
			return io.ErrUnexpectedEOF
		}
		w.remote = binary.BigEndian.Uint16(other[1:])
		copy(w.sendTag[:], other[3:])
		return nil
	}
	send := func() error { _, e := c.Write(mine[:]); return e }
	var err error
	if client {
		offer()
		if err = send(); err == nil {
			err = read()
		}
	} else if err = read(); err == nil {
		if w.remote != 0 {
			offer()
		}
		err = send()
	}
	if w.sock != nil && (err != nil || w.remote == 0) {
		w.sock.Close()
		w.sock = nil
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}
func (w *packetWire) Close() error {
	if w.sock != nil {
		w.sock.Close()
	}
	return w.channel.Close()
}
func (w *packetWire) Write(payload []byte) (int, error) {
	if len(payload) > netipc.PacketMax {
		return 0, io.ErrShortBuffer
	}
	if w.sock != nil {
		if len(payload) > netipc.PacketMax-16 {
			return 0, io.ErrShortBuffer
		}
		b := make([]byte, 16+len(payload))
		copy(b, w.sendTag[:])
		copy(b[16:], payload)
		if err := w.sock.Send(b, w.remote); err != nil {
			return 0, err
		}
		return len(payload), nil
	}
	w.SetWriteDeadline(time.Now().Add(3 * time.Second))
	// Streams and SCTP messages are limited to 16 KiB. Preserve datagram
	// boundaries, including empty datagrams, independently of TCP FIN frames.
	left := payload
	for {
		n := min(16382, len(left))
		b := make([]byte, n+2)
		binary.BigEndian.PutUint16(b, uint16(len(left)))
		copy(b[2:], left[:n])
		if _, err := w.channel.Write(b); err != nil {
			return 0, err
		}
		left = left[n:]
		if len(left) == 0 {
			return len(payload), nil
		}
	}
}
func (w *packetWire) Read(b []byte) (int, error) {
	if w.sock != nil {
		for {
			n, e := w.sock.Receive(b, w.remote)
			if e != nil {
				return 0, e
			}
			if n >= 16 && subtle.ConstantTimeCompare(w.receiveTag[:], b[:16]) == 1 {
				return copy(b, b[16:n]), nil
			}
		}
	}
	pos, remaining := 0, -1
	var frame [16384]byte
	for {
		n, err := w.channel.Read(frame[:])
		if err != nil {
			return 0, err
		}
		if n < 2 {
			return 0, io.ErrUnexpectedEOF
		}
		size := int(binary.BigEndian.Uint16(frame[:]))
		if remaining >= 0 && size != remaining || size+pos > min(netipc.PacketMax, len(b)) || n-2 != min(16382, size) {
			return 0, io.ErrShortBuffer
		}
		pos += copy(b[pos:], frame[2:n])
		remaining = size - (n - 2)
		if remaining == 0 {
			return pos, nil
		}
	}
}
func pumpPackets(ctx context.Context, edge, wire io.ReadWriteCloser, l *link) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{}, 3)
	idle := time.AfterFunc(netipc.PacketIdle, cancel)
	defer idle.Stop()
	w, _ := wire.(*packetWire)
	relay := w != nil && onRelay(w.channel)
	var workers int
	run := func(f func()) { workers++; go func() { defer func() { done <- struct{}{}; cancel() }(); f() }() }
	if w != nil && w.sock != nil {
		run(func() { var x [1]byte; w.channel.Read(x[:]) })
	}
	pump := func(dst, src io.ReadWriteCloser, out bool) {
		b := make([]byte, 65535)
		for ctx.Err() == nil {
			n, e := src.Read(b)
			if e != nil || ctx.Err() != nil {
				return
			}
			if n > netipc.PacketMax || (out && w != nil && w.sock != nil && n > netipc.PacketMax-16) {
				continue
			}
			if _, e = dst.Write(b[:n]); e != nil {
				// The host UDP stack can impose a smaller per-datagram limit.
				// Drop only the oversized packet, keeping the mapping usable.
				if _, ok := dst.(*net.UDPConn); ok && errors.Is(e, syscall.EMSGSIZE) {
					continue
				}
				return
			}
			idle.Reset(netipc.PacketIdle)
			if l != nil {
				if out {
					if w != nil && w.sock != nil {
						l.nativeDatagrams.Add(1)
					}
					l.tx.Add(int64(n))
				} else {
					l.rx.Add(int64(n))
				}
				if relay {
					l.perf.relay.Add(uint64(n))
				} else {
					l.perf.direct.Add(uint64(n))
				}
			}
		}
	}
	run(func() { pump(wire, edge, true) })
	run(func() { pump(edge, wire, false) })
	<-ctx.Done()
	edge.Close()
	wire.Close()
	for range workers {
		<-done
	}
}
func (l *link) accessPacket(ctx context.Context, conn net.Conn, c channel, s service) {
	if s.Protocol == "ping" {
		c.SetReadDeadline(time.Now().Add(4 * time.Second))
		var ok [1]byte
		if n, e := c.Read(ok[:]); e == nil && n == 1 && ok[0] == 1 && ctx.Err() == nil {
			conn.Write(ok[:])
		}
		return
	}
	if s.Protocol != "udp" {
		return
	}
	w, e := l.packetHandshake(c, true)
	if e != nil {
		return
	}
	defer l.track(onRelay(c))()
	pumpPackets(ctx, netipc.Packets{Conn: conn}, w, l)
}
func (l *link) servePacket(g *grant, t target, c channel) {
	if !t.addr.IsValid() || g.ctx.Err() != nil || !t.unchanged() || t.proxy.kind != "" {
		return
	}
	if g.svc.Protocol == "ping" {
		if !t.addr.Addr().Is4() || !t.addr.Addr().IsPrivate() || t.addr.Port() != 1 {
			return
		}
		now := time.Now().UnixMilli()
		old := l.lastEcho.Load()
		if now-old < 150 || !l.lastEcho.CompareAndSwap(old, now) {
			return
		}
		if echoTarget(g.ctx, t) && g.ctx.Err() == nil {
			c.SetWriteDeadline(time.Now().Add(time.Second))
			c.Write([]byte{1})
		}
		return
	}
	if g.svc.Protocol != "udp" {
		return
	}
	dst, err := net.DialUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(t.source.Addr(), 0)), net.UDPAddrFromAddrPort(t.addr))
	if err != nil {
		return
	}
	defer dst.Close()
	stop := context.AfterFunc(g.ctx, func() { c.Close(); dst.Close() })
	defer stop()
	w, e := l.packetHandshake(c, false)
	if e != nil {
		return
	}
	defer l.track(onRelay(c))()
	l.event("对方访问 · " + g.svc.Name + " · UDP")
	pumpPackets(g.ctx, dst, w, l)
}
