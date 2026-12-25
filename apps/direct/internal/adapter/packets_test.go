package adapter

import (
	"bytes"
	"context"
	"encoding/binary"
	"linkx.local/direct/internal/netipc"
	"linkx.local/direct/internal/testnic"
	"net"
	"net/netip"
	"testing"
	"time"
)

type echoObserver struct {
	testDevice
	replies chan []byte
}

func (d echoObserver) Write(batch [][]byte, off int) (int, error) {
	for _, b := range batch {
		d.replies <- bytes.Clone(b[off:])
	}
	return len(batch), nil
}
func TestEchoRequiresGrantAndResponse(t *testing.T) {
	src := netip.MustParseAddr("198.19.3.1")
	dst := netip.MustParseAddr("10.1.2.3")
	dev, _, err := testnic.New(src)
	if err != nil {
		t.Fatal(err)
	}
	d := echoObserver{testDevice{dev, map[netip.Prefix]bool{}}, make(chan []byte, 2)}
	r, err := newRouter(d, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	called := make(chan net.Conn, 2)
	r.packet = func(ctx context.Context, kind string, addr netip.AddrPort) (net.Conn, error) {
		if kind != "ping" || addr != netip.AddrPortFrom(dst, 1) {
			t.Error("wrong target")
		}
		a, b := net.Pipe()
		called <- b
		return a, nil
	}
	b := make([]byte, 37)
	b[0] = 0x45
	b[8] = 64
	b[9] = 1
	b[20] = 8
	b[36] = 7
	copy(b[12:], src.AsSlice())
	copy(b[16:], dst.AsSlice())
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)))
	binary.BigEndian.PutUint16(b[10:], ipSum(b[:20]))
	binary.BigEndian.PutUint16(b[22:], ipSum(b[20:]))
	sc := netipc.Scope{Prefix: netip.PrefixFrom(dst, 32)}
	r.setPolicy([]netipc.Scope{sc}, nil)
	r.echo(b)
	if len(r.echoSlots) != 0 {
		t.Fatal("TCP authorized ping")
	}
	sc.Protocol = "ping"
	r.setPolicy([]netipc.Scope{sc}, nil)
	b[36]++
	r.echo(b)
	b[36]--
	if len(r.echoSlots) != 0 {
		t.Fatal("bad checksum accepted")
	}
	r.echo(b)
	var reply net.Conn
	select {
	case reply = <-called:
	case <-time.After(time.Second):
		t.Fatal("missing request")
	}
	defer reply.Close()
	if len(d.replies) != 0 {
		t.Fatal("false positive reply")
	}
	if _, err := reply.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-d.replies:
		if ipSum(out[:20]) != 0 || ipSum(out[20:]) != 0 || out[20] != 0 || !bytes.Equal(out[12:16], dst.AsSlice()) || !bytes.Equal(out[16:20], src.AsSlice()) || !bytes.Equal(out[24:], b[24:]) {
			t.Fatal("bad reply")
		}
	case <-time.After(time.Second):
		t.Fatal("no echo")
	}
}
