//go:build linkx_et_test && cgo && (darwin || windows)

package transportlab

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	et "linkx.local/direct/internal/easytier"
)

func TestLocal(t *testing.T) {
	path, sha := os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA")
	if path == "" || os.Getenv("POLICY") == "" {
		t.Skip("use scripts/transport-lab.py")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	check := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	seed, _ := strconv.Atoi(os.Getenv("SEED"))
	loss, _ := strconv.Atoi(os.Getenv("LOSS"))

	sim := &sim{seed: seed}
	sim.loss.Store(-1)
	var a, b uint16
	outer := os.Getenv("OUTER")
	if outer == "tcp" {
		a, b = sim.stream(t)
	} else if outer == "udp" {
		delay, _ := strconv.Atoi(os.Getenv("DELAY"))
		a, b = sim.start(t, delay)
	}
	code := make([]byte, 24)
	rand.Read(code)
	sides := [2]*side{{host: true, code: code}, {host: false, code: code}}
	want := "direct"
	if outer == "relay" {
		want = "relay"
		h := sides[0]
		seed, port, e := et.Seed(ctx, path, sha, h.token("net"), h.token("secret"))
		check(e)
		defer seed.Close()
		a = port
		b = sim.relayLeg(t, port)
	}
	for i, s := range sides {
		var e error
		if outer == "relay" {
			s.pair, e = et.Leaf(ctx, s.host, s.token("net"), s.token("secret"), []uint16{a, b}[i], 0)
		} else {
			s.pair, e = et.Local(outer == "udp", ctx, path, sha, s.token("net"), s.token("secret"), s.host, []uint16{a, b}[i])
		}
		check(e)
		defer s.pair.Close()
		check(s.setupTLS())
	}
	time.Sleep(550 * time.Millisecond)
	verify := func() {
		for _, x := range sides {
			if route := et.Route(x.pair); route != want {
				t.Fatalf("route=%q want=%q", route, want)
			}
		}
	}
	until := time.Now().Add(7 * time.Second)
	for time.Now().Before(until) && (et.Route(sides[0].pair) == "" || et.Route(sides[1].pair) == "") {
		time.Sleep(100 * time.Millisecond)
	}
	verify()
	fmt.Println("BEFORE", want)
	run(t, ctx, sides, sim, loss)
	verify()
	fmt.Println("AFTER", want)
}
