package main

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// The opt-in integration test uses the deployed discovery API only for signaling.
// The two embedded clients exclusively gather loopback candidates and can only
// share their built-in page. Pairing material is deliberately omitted from logs.
func TestDuplexDesktopDiscovery(t *testing.T) {
	if os.Getenv("LINKX_TEST_DISCOVERY") != "1" {
		t.Skip("set LINKX_TEST_DISCOVERY=1 to test the deployed discovery API")
	}
	a, b := &desktop{loopback: true}, &desktop{loopback: true}
	defer a.dispatch(request{Action: "shutdown"})
	defer b.dispatch(request{Action: "shutdown"})
	do := func(d *desktop, req request) dashboard {
		t.Helper()
		result := d.dispatch(req)
		if result.Error != "" {
			t.Fatalf("%s %s failed: %s", req.Side, req.Action, result.Error)
		}
		return result
	}
	wait := func(d *desktop, side, phase string) *connection {
		t.Helper()
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			s := do(d, request{Action: "state"})
			c := s.Host
			if side == "guest" {
				c = s.Guest
			}
			if c == nil {
				t.Fatalf("missing %s", side)
			}
			if c.Phase == phase {
				return c
			}
			if c.Phase == "ended" {
				t.Fatalf("%s stopped while waiting for %s: %s", side, phase, c.Note)
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s did not reach %s", side, phase)
		return nil
	}
	for _, d := range []*desktop{a, b} {
		do(d, request{Action: "start", Side: "host", Demo: true})
	}
	aHost, bHost := wait(a, "host", "invite"), wait(b, "host", "invite")
	if a.dispatch(request{Action: "start", Side: "guest", Code: aHost.Code}).Error == "" {
		t.Fatal("accepted own invite")
	}
	do(a, request{Action: "start", Side: "guest", Code: bHost.Code})
	do(b, request{Action: "start", Side: "guest", Code: aHost.Code})
	for _, pair := range [][2]*desktop{{a, b}, {b, a}} {
		host, guest := wait(pair[0], "host", "verify"), wait(pair[1], "guest", "verify")
		if guest.Local != "" || host.Check == "" || host.Check != guest.Check {
			t.Fatal("invalid pre-approval state")
		}
		do(pair[0], request{Action: "approve", Side: "host", ID: host.ID, Code: host.Check})
	}
	read := func(d *desktop) {
		t.Helper()
		c := wait(d, "guest", "connected")
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Get("http://" + c.Local + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || !strings.Contains(string(data), "两台设备已直连") {
			t.Fatal("failed to fetch shared page")
		}
	}
	read(a)
	read(b)
	do(a, request{Action: "stop", Side: "host", ID: aHost.ID})
	wait(b, "guest", "ended")
	read(a)
	do(a, request{Action: "stop", Side: "guest", ID: wait(a, "guest", "connected").ID})
	wait(b, "host", "ended")
}
