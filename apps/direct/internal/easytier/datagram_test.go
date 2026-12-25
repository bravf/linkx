//go:build cgo && (darwin || windows)

package easytier

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"net"
	"os"
	"testing"
	"time"
)

func TestPairDatagrams(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" {
		t.Skip("native fixture")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("library")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := Engine{local: true, listen: uint16(ln.Addr().(*net.TCPAddr).Port)}
	ln.Close()
	token := func() string { b := make([]byte, 24); rand.Read(b); return base64.RawURLEncoding.EncodeToString(b) }
	name, secret := token(), token()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a, err := e.start(ctx, true, name, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := e.start(ctx, false, name, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for a.(*instance).peerCount() != 1 || b.(*instance).peerCount() != 1 {
		if startupPause(ctx, time.Now()) != nil {
			t.Fatal("path")
		}
	}
	x, err := a.(PacketFactory).OpenPacket()
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	y, err := b.(PacketFactory).OpenPacket()
	if err != nil {
		t.Fatal(err)
	}
	defer y.Close()
	left, right := x, y
	stop := context.AfterFunc(ctx, func() { left.Close(); right.Close() })
	defer stop()
	for _, n := range []int{0, 1, 32, 1200, 1400, 4096, 16384} {
		buf := make([]byte, n)
		rand.Read(buf)
		for range 2 {
			if err := x.Send(buf, y.Port()); err != nil {
				t.Fatal("send", err)
			}
			got := make([]byte, 65507)
			k, err := y.Receive(got, x.Port())
			if err != nil || !bytes.Equal(got[:k], buf) {
				t.Fatal(n, k, err)
			}
			x, y = y, x
		}
	}
}
