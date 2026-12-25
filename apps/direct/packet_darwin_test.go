package main

import (
	"golang.org/x/sys/unix"
	"linkx.local/direct/internal/netipc"
	"net"
	"testing"
	"time"
)

func TestOversizeDoesNotKillMapping(t *testing.T) {
	max, e := unix.SysctlUint32("net.inet.udp.maxdgram")
	if e != nil || max >= netipc.PacketMax {
		t.Skip("no separate system limit")
	}
	recv, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	defer recv.Close()
	send, e := net.DialUDP("udp4", nil, recv.LocalAddr().(*net.UDPAddr))
	if e != nil {
		t.Fatal(e)
	}
	defer send.Close()
	a, b := net.Pipe()
	defer b.Close()
	go pumpPackets(t.Context(), send, netipc.Packets{Conn: a}, nil)
	wire := netipc.Packets{Conn: b}
	wire.SetDeadline(time.Now().Add(time.Second))
	recv.SetDeadline(time.Now().Add(time.Second))
	for _, v := range [][]byte{make([]byte, max+1), []byte("kept")} {
		if _, e = wire.Write(v); e != nil {
			t.Fatal(e)
		}
	}
	buf := make([]byte, 65535)
	n, _, e := recv.ReadFromUDP(buf)
	if e != nil || string(buf[:n]) != "kept" {
		t.Fatal(max, n, e)
	}
}
