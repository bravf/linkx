package main

import (
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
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

func TestSignalCannotDecodeCorruptOrExpiredPairingCode(t *testing.T) {
	for _, code := range []string{"", "LX1.not-base64!", "wrong-prefix", "LX1." + strings.Repeat("A", maxSignal)} {
		if _, err := decode(code, webrtc.SDPTypeOffer); err == nil {
			t.Errorf("accepted malformed code %q", code)
		}
	}
}

func waitForPhase(t *testing.T, s *session, phase string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		v := s.snapshot()
		if v.Phase == phase {
			return
		}
		if v.Phase == "ended" {
			t.Fatalf("session ended before reaching %s: %s", phase, v.Note)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("session never reached %s, last state: %#v", phase, s.snapshot())
}

func TestPairingApprovalCreatesBoundedDirectTCPProxy(t *testing.T) {
	host, err := newSession(true, target{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer host.stop("测试结束。")
	if err = host.offer(); err != nil {
		t.Fatal(err)
	}
	inv, err := decode(host.snapshot().Code, webrtc.SDPTypeOffer)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := newSession(false, target{}, inv.Remote, true)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.stop("测试结束。")
	if err = guest.answer(inv); err != nil {
		t.Fatal(err)
	}
	if err = host.finish(guest.snapshot().Code); err != nil {
		t.Fatal(err)
	}
	if err = guest.approve(guest.snapshot().Check); err == nil {
		t.Fatal("visitor unexpectedly approved host access")
	}
	waitForPhase(t, host, "verify")
	waitForPhase(t, guest, "verify")
	if host.snapshot().Check != guest.snapshot().Check {
		t.Fatal("peers calculated different safety checks")
	}
	if err = host.approve(host.snapshot().Check); err != nil {
		t.Fatal(err)
	}
	waitForPhase(t, guest, "connected")
	local := guest.snapshot().Local
	if local == "" {
		t.Fatal("guest has no local proxy")
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + local + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "两台设备已直连") {
		t.Fatalf("unexpected proxied test page: status %d body %s", resp.StatusCode, body)
	}
	if err = host.approve(host.snapshot().Check); err == nil {
		t.Fatal("duplicate approval unexpectedly succeeded")
	}
	host.stop("测试撤销。")
	waitForPhase(t, guest, "ended")
	if guest.snapshot().Local != "" {
		t.Fatal("guest kept local proxy after revocation")
	}
}
