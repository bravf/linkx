package main

import (
	"bytes"
	"github.com/pion/stun/v4"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

func TestReject(t *testing.T) {
	addr := netip.MustParseAddrPort("127.0.0.1:5000")
	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.Fingerprint)
	req.Raw[len(req.Raw)-1] ^= 1
	other := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	other.Add(stun.AttrChangeRequest, []byte{0, 0, 0, 2})
	for _, in := range [][]byte{nil, req.Raw, req.Raw[:18], other.Raw, append(other.Raw, 0, 0, 0, 0), make([]byte, maxPacket+4), stun.MustBuild(stun.TransactionID, stun.BindingSuccess).Raw, stun.MustBuild(stun.TransactionID, stun.NewType(stun.MethodAllocate, stun.ClassRequest)).Raw} {
		if reply(in, addr) != nil {
			t.Fatal("unexpected response")
		}
	}
	l := newLimits()
	for i := 0; i < 60; i++ {
		if !l.allow(addr.Addr()) {
			t.Fatal("expected burst")
		}
	}
	if l.allow(addr.Addr()) {
		t.Fatal("expected rate limit")
	}
}

func binding(t *testing.T, network, dest string, remote bool) {
	t.Helper()
	c, err := net.DialTimeout(network, dest, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	if network == "udp4" {
		req.Add(stun.AttrChangeRequest, []byte{0, 0, 0, 0})
		if err := stun.Fingerprint.AddTo(req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.Write(req.Raw); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 512)
	var n int
	if network == "tcp4" {
		n, err = io.ReadFull(c, buf[:32])
	} else {
		n, err = c.Read(buf)
	}
	if err != nil {
		t.Fatal(err)
	}
	var resp stun.Message
	var mapped stun.XORMappedAddress
	if stun.Decode(buf[:n], &resp) != nil || resp.Type != stun.BindingSuccess || resp.TransactionID != req.TransactionID || mapped.GetFrom(&resp) != nil || mapped.Port == 0 || (network == "udp4" && stun.Fingerprint.Check(&resp) != nil) {
		t.Fatal("bad mapping response")
	}
	if remote {
		if !mapped.IP.IsGlobalUnicast() || mapped.IP.IsPrivate() {
			t.Fatal("expected public mapping")
		}
	} else {
		local := netip.MustParseAddrPort(c.LocalAddr().String())
		if !bytes.Equal(mapped.IP.To4(), local.Addr().AsSlice()) || int(local.Port()) != mapped.Port {
			t.Fatal("mapping mismatch")
		}
	}
}
func TestBinding(t *testing.T) {
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go serveTCP(tcp, newLimits())
	go serveUDP(u, newLimits())
	binding(t, "udp4", u.LocalAddr().String(), false)
	binding(t, "tcp4", tcp.Addr().String(), false)
}
func TestPublicBinding(t *testing.T) {
	if os.Getenv("LINKX_PUBLIC_STUN") != "1" {
		t.Skip("online verification disabled")
	}
	for _, network := range []string{"udp4", "tcp4"} {
		t.Run(network, func(t *testing.T) { binding(t, network, "linkx.mushayu.com:3478", true) })
	}
}
