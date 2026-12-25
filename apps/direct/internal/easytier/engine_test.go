package easytier

import (
	"strings"
	"testing"
)

func TestPairConfig(t *testing.T) {
	e := &Engine{seedPort: 23456}
	name, key := strings.Repeat("a", 32), strings.Repeat("b", 32)
	a, x, err := e.config(true, name, key)
	if err != nil {
		t.Fatal(err)
	}
	b, y, err := e.config(false, name, key)
	if err != nil || a == b || x == y {
		t.Fatal("endpoints must be distinct")
	}
	for _, doc := range []string{x, y} {
		for _, field := range []string{"p2p_only = false", "disable_relay_data = true", "private_mode = true", "use_smoltcp = true", `listeners = ["udp://0.0.0.0:0", "tcp://0.0.0.0:0"]`, "enable_exit_node = false", "accept_dns = false", "no_tun = true", "[secure_mode]", "enabled = true", name, key} {
			if !strings.Contains(doc, field) {
				t.Fatal("missing", field)
			}
		}
		for _, s := range []string{"stun_servers", "disable_upnp", "disable_p2p", "hole_punching", "enable_ipv6", "port_forward", "proxy_network", "socks5_proxy", "easytier.cn", "relay_all_peer_rpc = true"} {
			if strings.Contains(doc, s) {
				t.Fatal("unwanted setting", s)
			}
		}
	}
	if !strings.Contains(x, "tcp://127.0.0.1:23456") || !strings.Contains(y, "tcp://127.0.0.1:23456") {
		t.Fatal("unexpected rendezvous")
	}
	if _, _, err := (&Engine{}).config(true, name, key); err == nil {
		t.Fatal("missing rendezvous accepted")
	}
	if _, _, err := e.config(true, name, key[:31]+"\n"); err == nil {
		t.Fatal("invalid secret accepted")
	}
}

func TestIsolatedEndpointsDisableNetworkDiscovery(t *testing.T) {
	for _, e := range []Engine{{coordinator: true}, {local: true, listen: 23456}} {
		for _, host := range []bool{false, true} {
			_, doc, err := e.config(host, strings.Repeat("a", 32), strings.Repeat("b", 32))
			if err != nil || strings.Contains(doc, "0.0.0.0") || !strings.Contains(doc, "tcp://127.0.0.1:") {
				t.Fatal("local endpoints must stay on loopback", err)
			}
			for _, field := range []string{"stun_servers = []", "tcp_stun_servers = []", "stun_servers_v6 = []", "enable_ipv6 = false", "disable_upnp = true", "disable_p2p = true", "disable_tcp_hole_punching = true", "disable_udp_hole_punching = true", "private_mode = true"} {
				if !strings.Contains(doc, "\n"+field+"\n") {
					t.Fatal("missing local restriction", field)
				}
			}
		}
	}
}
