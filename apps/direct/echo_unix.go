//go:build !windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"net"
	"time"
)

func echoTarget(ctx context.Context, t target) bool {
	c, e := icmp.ListenPacket("udp4", t.source.Addr().String())
	if e != nil {
		return false
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	token := make([]byte, 16)
	rand.Read(token)
	msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{Seq: 1, Data: token}}
	b, e := msg.Marshal(nil)
	if e != nil {
		return false
	}
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, e = c.WriteTo(b, &net.UDPAddr{IP: t.addr.Addr().AsSlice()}); e != nil {
		return false
	}
	var buf [1500]byte
	for {
		n, a, e := c.ReadFrom(buf[:])
		if e != nil {
			return false
		}
		u, ok := a.(*net.UDPAddr)
		if !ok || !u.IP.Equal(t.addr.Addr().AsSlice()) {
			continue
		}
		m, e := icmp.ParseMessage(1, buf[:n])
		if e != nil || m.Type != ipv4.ICMPTypeEchoReply || m.Code != 0 {
			continue
		}
		echo, ok := m.Body.(*icmp.Echo)
		if ok && echo.Seq == 1 && bytes.Equal(echo.Data, token) {
			return true
		}
	}
}
