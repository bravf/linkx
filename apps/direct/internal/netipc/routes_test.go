package netipc

import (
	"net/netip"
	"testing"
)

func TestSelectionIncludesDefaultRoute(t *testing.T) {
	type row struct {
		p      string
		id     int
		metric uint64
	}
	rows := []row{{"0.0.0.0/0", 2, 50}, {"0.0.0.0/0", 3, 10}, {"::/0", 4, 5}, {"203.0.113.1/32", 9, 1}}
	check := func(addr string, want int) {
		t.Helper()
		got := selectInterface(netip.MustParseAddr(addr), map[int]bool{9: true}, func(_ map[int]bool, _ netip.Addr, add func(netip.Prefix, int, netip.Addr, uint64)) {
			for _, v := range rows {
				add(netip.MustParsePrefix(v.p), v.id, netip.Addr{}, v.metric)
			}
		})
		if got != want {
			t.Fatalf("%s: interface %d, want %d", addr, got, want)
		}
	}
	check("203.0.113.1", 3)
	check("2001:db8::4", 4)
	rows = append(rows, row{"203.0.113.0/24", 6, 200})
	check("203.0.113.1", 6)
	rows = append(rows, row{"203.0.113.1/32", 7, 20})
	check("203.0.113.1", 0)
}
