// linkx-stun supplies IPv4 Binding responses only. It has no access to the
// discovery store, no relay allocation and never sends to a supplied address.
package main

import (
	"encoding/binary"
	"flag"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/pion/stun/v4"
	"golang.org/x/time/rate"
)

const maxPacket = 512

func reply(in []byte, peer netip.AddrPort) []byte {
	if len(in) < 20 || len(in) > maxPacket || len(in)%4 != 0 || int(binary.BigEndian.Uint16(in[2:])) != len(in)-20 || !peer.Addr().Is4() || peer.Port() == 0 {
		return nil
	}
	var req stun.Message
	if stun.Decode(in, &req) != nil || req.Type != stun.BindingRequest {
		return nil
	}
	for i, a := range req.Attributes {
		switch a.Type {
		case stun.AttrFingerprint:
			if i != len(req.Attributes)-1 || stun.Fingerprint.Check(&req) != nil {
				return nil
			}
		case stun.AttrChangeRequest:
			// EasyTier sends an all-zero CHANGE-REQUEST for ordinary mappings.
			// A single address cannot perform RFC 5780 alternate-source tests.
			if len(a.Value) != 4 || binary.BigEndian.Uint32(a.Value) != 0 {
				return nil
			}
		case stun.AttrSoftware:
		default:
			return nil
		}
	}
	mapped := &stun.XORMappedAddress{IP: net.IP(peer.Addr().AsSlice()), Port: int(peer.Port())}
	msg, err := stun.Build(&req, stun.BindingSuccess, mapped)
	if err != nil {
		return nil
	}
	if req.Contains(stun.AttrFingerprint) {
		if stun.Fingerprint.AddTo(msg) != nil {
			return nil
		}
	}
	return msg.Raw
}

// Fixed-size buckets avoid storing addresses or growing a client map.
type limits struct {
	global  *rate.Limiter
	buckets [1024]*rate.Limiter
	mu      sync.Mutex
}

func newLimits() *limits { return &limits{global: rate.NewLimiter(500, 250)} }
func (l *limits) allow(ip netip.Addr) bool {
	key := ip.As4()
	i := (binary.BigEndian.Uint32(key[:]) * 2654435761) >> 22
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets[i] == nil {
		l.buckets[i] = rate.NewLimiter(25, 60)
	}
	return l.buckets[i].Allow() && l.global.Allow()
}
func serveUDP(c *net.UDPConn, l *limits) error {
	var buf [maxPacket + 1]byte
	for {
		n, p, err := c.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			return err
		}
		if !l.allow(p.Addr()) {
			continue
		}
		if out := reply(buf[:n], p); out != nil {
			_, _ = c.WriteToUDPAddrPort(out, p)
		}
	}
}
func handle(c *net.TCPConn, p netip.AddrPort) {
	defer c.Close()
	if c.SetDeadline(time.Now().Add(4*time.Second)) != nil {
		return
	}
	var buf [maxPacket]byte
	if _, err := io.ReadFull(c, buf[:20]); err != nil {
		return
	}
	n := 20 + int(binary.BigEndian.Uint16(buf[2:]))
	if n > len(buf) {
		return
	}
	if _, err := io.ReadFull(c, buf[20:n]); err != nil {
		return
	}
	if out := reply(buf[:n], p); out != nil {
		_, _ = c.Write(out)
	}
}
func serveTCP(ln *net.TCPListener, l *limits) error {
	slots := make(chan struct{}, 96)
	for {
		c, err := ln.AcceptTCP()
		if err != nil {
			return err
		}
		p := c.RemoteAddr().(*net.TCPAddr).AddrPort()
		if !l.allow(p.Addr()) {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); handle(c, p) }()
		default:
			c.Close()
		}
	}
}
func main() {
	bind := flag.String("listen", "127.0.0.1:3478", "IPv4 address and port")
	flag.Parse()
	addr, err := netip.ParseAddrPort(*bind)
	if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
		log.Fatal("invalid IPv4 listen address")
	}
	udp, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		log.Fatal(err)
	}
	tcp, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		log.Fatal(err)
	}
	errs := make(chan error, 2)
	go func() { errs <- serveUDP(udp, newLimits()) }()
	go func() { errs <- serveTCP(tcp, newLimits()) }()
	log.Fatal(<-errs)
}
