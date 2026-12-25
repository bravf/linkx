package adapter

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"linkx.local/direct/internal/netipc"
	"linkx.local/direct/internal/testnic"
)

type namedDevice struct {
	testDevice
	path string
}

func (d namedDevice) SyncNames(names map[string]netip.Addr) (map[string]bool, error) {
	return writeNames(d.path, names)
}

func TestOriginalAddressFamilies(t *testing.T) {
	for _, a := range []string{"203.0.113.20:8443", "[2001:db8::20]:8443", "198.19.4.26:8443"} {
		t.Run(a, func(t *testing.T) {
			source := netip.MustParseAddr("198.19.3.1")
			dest := netip.MustParseAddrPort(a)
			sc := netipc.Scope{Original: true, Prefix: netip.PrefixFrom(dest.Addr(), dest.Addr().BitLen()), Port: dest.Port()}
			if netipc.Alias(dest.Addr()) {
				sc.Name = "git.office.test"
			}
			dev, host, e := testnic.New(source)
			if e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(t.TempDir(), "hosts")
			old := []byte("127.0.0.1 localhost\r\n# managed by another program\r\n")
			if e = os.WriteFile(path, old, 0644); e != nil {
				t.Fatal(e)
			}
			d := namedDevice{testDevice{dev, map[netip.Prefix]bool{}}, path}
			r, e := newRouter(d, source, func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
				if addr != dest {
					t.Errorf("wrong destination %v", addr)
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
			if e = r.sync([]netipc.Scope{sc}, nil); e != nil || len(r.scopes) != 1 {
				t.Fatalf("sync: %v %s", e, r.warning)
			}
			if sc.Name != "" {
				data, _ := os.ReadFile(path)
				if !bytes.Contains(data, []byte("198.19.4.26\tgit.office.test\t"+marker)) {
					t.Fatalf("missing record: %q", data)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			c, e := host.DialContextTCPAddrPort(ctx, dest)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			if _, e = c.Write([]byte("ping")); e != nil {
				t.Fatal(e)
			}
			buf := make([]byte, 4)
			if _, e = io.ReadFull(c, buf); e != nil || string(buf) != "ping" {
				t.Fatalf("echo %q: %v", buf, e)
			}
			if other, e := host.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(dest.Addr(), 8444)); e == nil {
				other.Close()
				t.Fatal("extra port open")
			}
			if e = r.sync(nil, nil); e != nil || len(d.routes) > 0 {
				t.Fatal("stale routes")
			}
			data, e := os.ReadFile(path)
			if e != nil || !bytes.Equal(old, data) {
				t.Fatal("did not restore hosts")
			}
		})
	}
}
func TestTemporaryNamesKeepLocalOverrides(t *testing.T) {
	old := []byte("127.0.0.1 localhost\n10.0.0.1 service git.Office.test. # pinned\n# LinkX managed v1\n")
	ip := netip.MustParseAddr("198.19.2.4")
	req := map[string]netip.Addr{"git.office.test": ip, "demo.office.test": netip.MustParseAddr("198.19.2.5")}
	data, ok, e := editNames(old, req)
	if e != nil || !bytes.HasSuffix(data, old) || ok["git.office.test"] || !ok["demo.office.test"] {
		t.Fatalf("%s %v", data, e)
	}
	again, _, _ := editNames(data, req)
	if !bytes.Equal(again, data) {
		t.Fatal("non-idempotent")
	}
	changed := append(data, []byte("# manual edit\n")...)
	after, _, _ := editNames(changed, nil)
	if !bytes.Equal(after, append(old, []byte("# manual edit\n")...)) {
		t.Fatalf("%q", after)
	}
	for _, bad := range []string{"*.office.test", "host", "linkx.mushayu.com", "example.localhost", "a.test\nfoo", "10.1.1.1", "api.test #comment"} {
		if _, _, e := editNames(nil, map[string]netip.Addr{bad: ip}); e == nil {
			t.Fatal("accepted invalid name", bad)
		}
	}
	if _, _, e := editNames(nil, map[string]netip.Addr{"example.test": netip.MustParseAddr("203.0.113.12")}); e == nil {
		t.Fatal("arbitrary address allowed")
	}
}

func TestNamesPreserveOriginalFile(t *testing.T) {
	for _, old := range []string{"", "127.0.0.1 localhost", "# comment\r\n", "\xef\xbb\xbf127.0.0.1 localhost\r\n# end"} {
		req := map[string]netip.Addr{"demo.office.test": netip.MustParseAddr("198.19.3.5")}
		data, _, e := editNames([]byte(old), req)
		if e != nil {
			t.Fatal(e)
		}
		again, _, _ := editNames(data, req)
		if !bytes.Equal(again, data) {
			t.Fatal("rewrote unchanged hosts")
		}
		restored, _, e := editNames(again, nil)
		if e != nil || string(restored) != old {
			t.Fatalf("original %q restored %q", old, restored)
		}
	}
}
