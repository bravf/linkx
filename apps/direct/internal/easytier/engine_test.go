package easytier

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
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
		for _, field := range []string{"p2p_only = true", "disable_relay_data = true", "disable_upnp = true", "enable_exit_node = false", "accept_dns = false", "no_tun = true", "[secure_mode]", "enabled = true", name, key} {
			if !strings.Contains(doc, field) {
				t.Fatal("missing", field)
			}
		}
		for _, s := range []string{"port_forward", "proxy_network", "socks5_proxy", "easytier.cn", "relay_all_peer_rpc = true"} {
			if strings.Contains(doc, s) {
				t.Fatal("unwanted setting", s)
			}
		}
	}
	if !strings.Contains(x, "tcp://127.0.0.1:23456") || strings.Count(y, LinkXSTUN) != 2 || strings.Count(y, CloudflareSTUN) != 1 || !strings.Contains(y, `tcp_stun_servers = ["linkx.mushayu.com:3478", "turn.cloudflare.com:3478", "global.turn.twilio.com:3478"]`) {
		t.Fatal("unexpected rendezvous")
	}
	seed := &Engine{coordinator: true}
	_, cfg, err := seed.config(false, name, key)
	if err != nil || strings.Contains(cfg, "0.0.0.0") || strings.Contains(cfg, LinkXSTUN) || strings.Contains(cfg, CloudflareSTUN) || !strings.Contains(cfg, "disable_p2p = true") || !strings.Contains(cfg, "private_mode = true") {
		t.Fatal("coordinator must be local only")
	}
	if _, _, err := (&Engine{}).config(true, name, key); err == nil {
		t.Fatal("missing rendezvous accepted")
	}
	if _, _, err := e.config(true, name, key[:31]+"\n"); err == nil {
		t.Fatal("invalid secret accepted")
	}
}

func TestRingIsScopedToLocalCoordinator(t *testing.T) {
	name, key := strings.Repeat("a", 32), strings.Repeat("b", 32)
	id := uuid.New()
	host := Engine{seedID: id, seedPort: 23456}
	seed := Engine{seedID: id, coordinator: true}
	_, cfg, err := host.config(true, name, key)
	if err != nil || !strings.Contains(cfg, "ring://"+id.String()) || strings.Contains(cfg, "tcp://127.0.0.1:23456") {
		t.Fatal("host must use only the process-local connector")
	}
	_, guest, err := host.config(false, name, key)
	if err != nil || strings.Contains(guest, id.String()) || !strings.Contains(guest, "tcp://127.0.0.1:23456") {
		t.Fatal("guest must use only its authenticated bridge")
	}
	_, coord, err := seed.config(false, name, key)
	if err != nil || !strings.Contains(coord, `instance_id = "`+id.String()+`"`) || strings.Contains(coord, CloudflareTCP) || strings.Contains(coord, TwilioTCP) {
		t.Fatal("coordinator must not contact STUN")
	}
}

func TestWatchOnlyRestartsStalledCoordination(t *testing.T) {
	for _, host := range []bool{false, true} {
		var w joinWatch
		start := time.Now()
		sample := func(d time.Duration, state string, want error) {
			t.Helper()
			if got := w.sample(start.Add(d*time.Second), state, host); got != want {
				t.Fatalf("host=%v t=%d state=%s got %v want %v", host, d, state, got, want)
			}
		}
		sample(0, "waiting", nil)
		sample(33, "waiting", nil)
		sample(34, "both", nil)
		sample(200, "connected", nil)
		sample(201, "waiting", nil)
		sample(230, "unavailable", nil)
		sample(260, "waiting", nil)
		if host {
			sample(295, "waiting", ErrCoordination)
		} else {
			sample(295, "waiting", nil)
			sample(325, "waiting", ErrCoordination)
		}
	}
}
