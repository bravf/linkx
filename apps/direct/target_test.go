package main

import (
	"net/netip"

	"testing"
)

func TestSelectTargetUsesSpecificPrivateNetworkAndValidatesDestination(t *testing.T) {
	nets := []binding{
		{Prefix: netip.MustParsePrefix("192.168.1.10/24"), index: 2},
		{Prefix: netip.MustParsePrefix("192.168.1.10/25"), index: 3},
	}
	got, err := selectTarget("192.168.1.109", 443, nets)
	if err != nil {
		t.Fatal(err)
	}
	if got.iface != 3 || got.source.String() != "192.168.1.10/25" {
		t.Fatalf("unexpected selected network: %#v", got)
	}
	for _, tc := range []struct {
		host string
		port int
	}{
		{"192.168.1.109", 0},
		{"192.168.1.109", 65536},
		{"203.0.113.44", 443},
		{"192.168.1.255", 443},
		{"192.168.1.10", 443},
		{"192.168.1.109:443", 443},
		{"192.168.1.109", 443},
	} {
		_, e := selectTarget(tc.host, tc.port, nets)
		if tc.host == "192.168.1.109" && tc.port == 443 {
			if e != nil {
				t.Fatalf("valid target rejected: %v", e)
			}
			continue
		}
		if e == nil {
			t.Errorf("accepted invalid target %q port %d", tc.host, tc.port)
		}
	}
}

func TestSelectTargetRejectsNetworkAndBroadcastAddresses(t *testing.T) {
	nets := []binding{{Prefix: netip.MustParsePrefix("10.4.8.12/24"), index: 1}}
	for _, host := range []string{"10.4.8.0", "10.4.8.255"} {
		if _, e := selectTarget(host, 80, nets); e == nil {
			t.Errorf("accepted reserved subnet address %s", host)
		}
	}
}
