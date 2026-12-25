package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"linkx.local/direct/internal/easytier"
)

func TestSTUNConfiguration(t *testing.T) {
	for _, outside := range []bool{false, true} {
		pc, err := newDirectPC(outside, false)
		if err != nil {
			t.Fatal(err)
		}
		cfg := pc.GetConfiguration()
		pc.Close()
		if !outside {
			if len(cfg.ICEServers) != 0 {
				t.Fatal("local mode must not contact STUN")
			}
			continue
		}
		if len(cfg.ICEServers) != 1 || strings.Join(cfg.ICEServers[0].URLs, ",") != "stun:"+easytier.LinkXSTUN+",stun:"+easytier.CloudflareSTUN {
			t.Fatal("unexpected STUN list")
		}
	}
}

// No offer is sent to discovery. Only STUN mapping requests leave the machine.
func TestOnlineSTUNGather(t *testing.T) {
	if os.Getenv("LINKX_PUBLIC_STUN") != "1" {
		t.Skip("online verification disabled")
	}
	pc, err := newDirectPC(true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := pc.CreateDataChannel("mapping", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	desc, err := gatherDirect(context.Background(), pc, offer)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(desc.SDP, " typ srflx") {
		t.Fatal("no public candidate")
	}
	t.Logf("gathered %d server-reflexive candidates in %s", strings.Count(desc.SDP, " typ srflx"), time.Since(started))
}
