package adapter

import (
	"context"
	"golang.zx2c4.com/wireguard/tun"
	"io"
	"linkx.local/direct/internal/netipc"
	"linkx.local/direct/internal/testnic"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

type testDevice struct {
	tun.Device
	routes map[netip.Prefix]bool
}

func (d testDevice) Add(ip netip.Prefix) error    { d.routes[ip] = true; return nil }
func (d testDevice) Remove(ip netip.Prefix) error { delete(d.routes, ip); return nil }

func TestOriginalIPv4PacketPath(t *testing.T) {
	source := netip.MustParseAddr("198.19.1.1")
	dst := netip.MustParseAddrPort("192.168.1.109:8080")
	dev, host, e := testnic.New(source)
	if e != nil {
		t.Fatal(e)
	}
	virtual := testDevice{dev, map[netip.Prefix]bool{}}
	r, e := newRouter(virtual, source, func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
		if addr != dst {
			t.Error("wrong target")
		}
		a, b := net.Pipe()
		go func() { defer b.Close(); io.Copy(b, b) }()
		return a, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	defer r.close()
	go r.pumpIn()
	go r.pumpOut()
	if e = r.sync([]netipc.Scope{{Prefix: netip.PrefixFrom(dst.Addr(), 32), Port: dst.Port()}}, nil); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !virtual.routes[netip.PrefixFrom(dst.Addr(), 32)] {
		t.Fatal("missing /32 route")
	}
	c, e := host.DialContextTCPAddrPort(ctx, dst)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if _, e = c.Write([]byte("GET / HTTP/1.1")); e != nil {
		t.Fatal(e)
	}
	data := make([]byte, 14)
	if _, e = io.ReadFull(c, data); e != nil || string(data) != "GET / HTTP/1.1" {
		t.Fatalf("packet path %q %v", data, e)
	}
	if bad, e := host.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(dst.Addr(), 8081)); e == nil {
		bad.Close()
		t.Fatal("unshared port was accepted")
	}
	if e = r.sync([]netipc.Scope{{Prefix: netip.PrefixFrom(dst.Addr(), 32), Port: dst.Port()}}, []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}); e != nil || len(virtual.routes) != 0 {
		t.Fatal("local network lost priority")
	}
	if e = r.sync([]netipc.Scope{{Prefix: netip.MustParsePrefix("8.8.8.8/32"), Port: 53}}, nil); e == nil {
		t.Fatal("public route accepted")
	}
}

type selectiveFailure struct {
	testDevice
	rejectAdd, rejectRemove netip.Prefix
}

func (d *selectiveFailure) Add(p netip.Prefix) error {
	if p == d.rejectAdd {
		return os.ErrPermission
	}
	return d.testDevice.Add(p)
}
func (d *selectiveFailure) Remove(p netip.Prefix) error {
	if p == d.rejectRemove {
		return os.ErrPermission
	}
	return d.testDevice.Remove(p)
}
func TestIndependentRouteFailureAndRetry(t *testing.T) {
	a := netipc.Scope{Prefix: netip.MustParsePrefix("10.7.0.10/32"), Port: 80}
	b := netipc.Scope{Prefix: netip.MustParsePrefix("10.7.0.20/32"), Port: 443}
	dev := &selectiveFailure{testDevice: testDevice{routes: map[netip.Prefix]bool{}}, rejectAdd: b.Prefix}
	r := router{dev: dev, configured: map[netip.Prefix]bool{}}
	sync := func(want ...netipc.Scope) {
		t.Helper()
		if e := r.sync(want, nil); e != nil {
			t.Fatal(e)
		}
	}
	sync(a, b)
	if len(r.scopes) != 1 || r.scopes[0] != a || r.warning == "" || r.allowed(netip.AddrPortFrom(b.Prefix.Addr(), 443)) {
		t.Fatal("failed route was published")
	}
	dev.rejectAdd = netip.Prefix{}
	sync(a, b)
	if len(r.scopes) != 2 || r.warning != "" {
		t.Fatal("route did not recover")
	}
	dev.rejectRemove = a.Prefix
	sync(b)
	if r.warning == "" || r.allowed(netip.AddrPortFrom(a.Prefix.Addr(), 80)) || !r.allowed(netip.AddrPortFrom(b.Prefix.Addr(), 443)) {
		t.Fatal("removal failure affected policy")
	}
	dev.rejectRemove = netip.Prefix{}
	sync(b)
	if dev.routes[a.Prefix] || r.warning != "" {
		t.Fatal("removal was not retried")
	}
}

func TestParentFailurePreservesGrantedChild(t *testing.T) {
	host := netipc.Scope{Prefix: netip.MustParsePrefix("10.7.2.3/32"), Port: 443}
	parent := netipc.Scope{Prefix: netip.MustParsePrefix("10.7.2.0/24")}
	dev := &selectiveFailure{testDevice: testDevice{routes: map[netip.Prefix]bool{}}, rejectAdd: parent.Prefix}
	r := router{dev: dev, configured: map[netip.Prefix]bool{}}
	if err := r.sync([]netipc.Scope{host}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.sync([]netipc.Scope{host, parent}, nil); err != nil {
		t.Fatal(err)
	}
	if !dev.routes[host.Prefix] || len(r.scopes) != 1 || r.scopes[0] != host || !r.allowed(netip.MustParseAddrPort("10.7.2.3:443")) || r.allowed(netip.MustParseAddrPort("10.7.2.3:80")) {
		t.Fatal("parent failure changed the host grant")
	}
}

func TestLocalPortDispatch(t *testing.T) {
	for _, ip := range []string{"203.0.113.1", "2001:db8::2", "192.168.1.5"} {
		addr := netip.MustParseAddr(ip)
		sc := netipc.Scope{Prefix: netip.PrefixFrom(addr, addr.BitLen()), Original: true, Port: 443}
		r := router{scopes: []netipc.Scope{sc}, connectLocal: func(context.Context, netip.AddrPort) (net.Conn, error) { panic("dispatch only") }}
		a := netip.AddrPortFrom(addr, 22)
		if ok, local := r.path(a); !ok || !local {
			t.Fatal("unmatched port lost local dispatch", ip)
		}
		sc.Port = 22
		r.scopes = append(r.scopes, sc)
		if ok, local := r.path(a); !ok || local {
			t.Fatal("grant overridden by local dispatch", ip)
		}
		r.scopes = nil
		if ok, _ := r.path(a); ok {
			t.Fatal("stale flow")
		}
	}
}
