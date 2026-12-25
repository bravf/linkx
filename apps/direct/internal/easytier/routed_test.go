//go:build cgo && (darwin || windows)

package easytier

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// A private native seed with no LinkX signaling, WebRTC, or relay socket.
// Disable all peer-to-peer candidates to exercise real forwarded data.
func TestIndependentSeed(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" {
		t.Skip("requires native build")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("library")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 16*time.Second)
	defer cancel()
	token := func() string { b := make([]byte, 24); rand.Read(b); return base64.RawURLEncoding.EncodeToString(b) }
	name, key := token(), token()
	seed, err := (&Engine{coordinator: true}).start(ctx, false, name, key)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	port, err := seed.(*instance).seedPort(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := Engine{local: true, seedPort: port}
	a, err := e.start(ctx, true, name, key)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := e.start(ctx, false, name, key)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	got := make(chan net.Conn, 1)
	go func() { c, _ := a.Connect(ctx); got <- c }()
	x, err := b.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	y := <-got
	if y == nil {
		t.Fatal("accept")
	}
	defer y.Close()
	if seed.(*instance).peerCount() != 2 || a.(*instance).peerCount() != 1 || b.(*instance).peerCount() != 1 {
		t.Fatal("unexpected topology")
	}
	x.SetDeadline(time.Now().Add(3 * time.Second))
	y.SetDeadline(time.Now().Add(3 * time.Second))
	var data [4]byte
	if _, err = x.Write([]byte("test")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(y, data[:]); err != nil || string(data[:]) != "test" {
		t.Fatal("tcp", err)
	}
	u, err := a.(PacketFactory).OpenPacket()
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	v, err := b.(PacketFactory).OpenPacket()
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	stop := context.AfterFunc(ctx, func() { v.Close() })
	defer stop()
	if err = u.Send([]byte("pong"), v.Port()); err != nil {
		t.Fatal(err)
	}
	if n, err := v.Receive(data[:], u.Port()); err != nil || n != 4 || string(data[:]) != "pong" {
		t.Fatal("udp", err)
	}
	// The FFI shares one reduced snapshot for three seconds. A new pair
	// can be absent from that snapshot, but must never appear as direct.
	until := time.Now().Add(5 * time.Second)
	for _, endpoint := range []Pair{a, b} {
		peer := &assistedPair{Pair: endpoint}
		for {
			path := peer.TargetPath()
			if path == "relay" {
				break
			}
			if path != "" || time.Now().After(until) {
				t.Fatal("wrong or missing relayed route", path)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	t.Log("native seed forwarded TCP and UDP, no old signaling or relay")
}

func TestRoutedRoleBoundaries(t *testing.T) {
	for _, seed := range []bool{true, false} {
		e := Engine{seedPort: 23456, coordinator: seed}
		_, doc, err := e.config(false, strings.Repeat("a", 32), strings.Repeat("b", 32))
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"p2p_only = false", "private_mode = true", "no_tun = true", "enable_exit_node = false", `relay_network_whitelist = ""`, "enable_encryption = true"} {
			if !strings.Contains(doc, field) {
				t.Fatal(field)
			}
		}
		if strings.Contains(doc, "disable_relay_data = false") != seed {
			t.Fatal("endpoint forwarding policy")
		}
		if seed && (!strings.Contains(doc, `listeners = ["tcp://127.0.0.1:0"]`) || !strings.Contains(doc, "disable_p2p = true")) {
			t.Fatal("bootstrap should be local")
		}
	}
	for _, raw := range []string{
		`{"routes":[{"hostname":"linkx-3","peer_id":42,"next_hop_peer_id":42,"cost":1}]}`,
		`{"routes":[{"hostname":"linkx-1","peer_id":2,"next_hop_peer_id":3,"cost":1}]}`,
		`{"routes":[{"hostname":"linkx-1","peer_id":2,"next_hop_peer_id":2,"cost":1},{"hostname":"linkx-1","peer_id":3,"next_hop_peer_id":3,"cost":1}]}`,
	} {
		if targetPath([]byte(raw), false) != "" {
			t.Fatal("ambiguous or unrelated route reported as active")
		}
	}
}
