//go:build cgo && (darwin || windows)

package easytier

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestNativeStream(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" {
		t.Skip("requires the LinkX native build")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("library failed verification")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	pair := func() (net.Conn, net.Conn) {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		e := &Engine{local: true, listen: uint16(ln.Addr().(*net.TCPAddr).Port)}
		ln.Close()
		name, secret := token(), token()
		a, err := e.start(ctx, true, name, secret)
		if err != nil {
			t.Fatal("host", err)
		}
		t.Cleanup(a.Close)
		b, err := e.start(ctx, false, name, secret)
		if err != nil {
			t.Fatal("guest", err)
		}
		t.Cleanup(b.Close)
		type result struct {
			c   net.Conn
			err error
		}
		ch := make(chan result, 1)
		go func() { c, err := a.Connect(ctx); ch <- result{c, err} }()
		cli, err := b.Connect(ctx)
		if err != nil {
			t.Fatal("dial", err)
		}
		t.Cleanup(func() { cli.Close() })
		r := <-ch
		if r.err != nil {
			t.Fatal("accept", r.err)
		}
		t.Cleanup(func() { r.c.Close() })
		t.Log("independent pair established")
		return r.c, cli
	}
	a, b := pair()
	c, d := pair()
	check := func(src, dst net.Conn) {
		t.Helper()
		payload := make([]byte, 128*1024)
		rand.Read(payload)
		got := make([]byte, len(payload))
		done := make(chan error, 1)
		src.SetWriteDeadline(time.Now().Add(5 * time.Second))
		dst.SetReadDeadline(time.Now().Add(5 * time.Second))
		go func() { _, err := src.Write(payload); done <- err }()
		if _, err := io.ReadFull(dst, got); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || !bytes.Equal(got, payload) {
			t.Fatal("payload", err)
		}
	}
	check(a, b)
	check(b, a)
	check(c, d)
	check(d, c)
	// The virtual stack must never proxy an arbitrary TCP port to this host.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	localPort := uint16(ln.Addr().(*net.TCPAddr).Port)
	if localPort == port {
		t.Fatal("fixture port collision")
	}
	if _, err := b.(*stream).s.submit(1, 0, nil, localPort); err == nil {
		t.Fatal("ungranted host port was exposed on the virtual address")
	}
	ln.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, err := ln.Accept(); err == nil {
		conn.Close()
		t.Fatal("native stack connected to a local-only service")
	} else if !os.IsTimeout(err) {
		t.Fatal(err)
	}
	check(b, a)
	t.Log("local-only service remained isolated")
	a.Close()
	b.Close()
	check(d, c)
	c.SetReadDeadline(time.Time{})
	closed := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 1)); closed <- err }()
	time.Sleep(50 * time.Millisecond)
	c.(*stream).s.Close()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("read succeeded after close")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked read did not wake")
	}
}

// With no direct transport the rendezvous node must see both endpoints,
// but never carry a service connection or present it as direct.
func TestNativeRendezvousOnly(t *testing.T) {
	testNativeRendezvous(t, false)
}

func TestNativeRendezvousRecovery(t *testing.T) {
	if os.Getenv("LINKX_RECOVERY_TEST") != "1" {
		t.Skip("long native watchdog test")
	}
	testNativeRendezvous(t, true)
}

func testNativeRendezvous(t *testing.T, recoverFirst bool) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" {
		t.Skip("requires the LinkX native build")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("library failed verification")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	name, key := token(), token()
	ch := make(chan net.Conn, 1)
	accept := func(ctx context.Context) (net.Conn, error) {
		select {
		case c := <-ch:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	connect := func(ctx context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case ch <- a:
			return b, nil
		case <-ctx.Done():
			a.Close()
			b.Close()
			return nil, ctx.Err()
		}
	}
	e := &Engine{local: true}
	a, err := e.Start(ctx, true, name, key, accept)
	if err != nil {
		t.Fatal("host", err)
	}
	if recoverFirst {
		d := a.(Reporter).Diagnostics()
		if d.Join != "bridge" || d.Coordinator != "waiting" {
			a.Close()
			t.Fatal("unexpected state before remote admission", d)
		}
		if _, err := a.Connect(ctx); err != ErrCoordination {
			a.Close()
			t.Fatal("stalled coordination not detected", err)
		}
		a.Close()
		t.Log("watchdog detected missing remote, restarting with same session identity")
		a, err = e.Start(ctx, true, name, key, accept)
		if err != nil {
			t.Fatal("rebuild", err)
		}
	}
	defer a.Close()
	b, err := e.Start(ctx, false, name, key, connect)
	if err != nil {
		t.Fatal("guest", err)
	}
	defer b.Close()
	seed := a.(*assistedPair).seed.(*instance)
	for seed.peerCount() != 2 {
		if pause(ctx) != nil {
			t.Fatal("coordinator did not see both endpoints", seed.peerCount())
		}
	}
	if d := a.(Reporter).Diagnostics(); d.Join != "ready" || d.Coordinator != "both" {
		t.Fatal("host readiness", d)
	}
	if d := b.(Reporter).Diagnostics(); d.Join != "ready" || d.Coordinator != "connected" {
		t.Fatal("guest readiness", d)
	}
	t.Log("coordinator authenticated both endpoints")
	time.Sleep(2 * time.Second)
	cli := b.(*assistedPair).Pair.(*instance)
	if _, err := cli.call(1, 0, nil); err == nil {
		t.Fatal("coordinator forwarded a service stream without P2P")
	}
	if seed.peerCount() != 2 {
		t.Fatal("coordinator connection dropped")
	}
}

func TestNativeReport(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" || os.Getenv("LINKX_PUBLIC_STUN") != "1" {
		t.Skip("requires native library and STUN opt-in")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("load")
	}
	// Isolated endpoint with no externally supplied peers or published grants.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	pair, err := (&Engine{}).Start(ctx, false, token(), token(), func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	defer pair.Close()
	for {
		d := pair.(Reporter).Diagnostics()
		if !d.Valid() {
			t.Fatal("invalid report")
		}
		if d.UDP != "" && d.TCP != "" {
			t.Logf("native UDP NAT %s, TCP NAT %s", d.UDP, d.TCP)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("incomplete STUN response: UDP %q TCP %q", d.UDP, d.TCP)
		case <-time.After(time.Second):
		}
	}
}

func TestNativeNetworkChangeIsActionable(t *testing.T) {
	for _, code := range []int{10, -10} {
		if got := ConnectFailure(status(code)); got != "网络已变化，正在重新建立直连" {
			t.Fatal(got)
		}
	}
	if status(2) != os.ErrDeadlineExceeded || status(4) != net.ErrClosed {
		t.Fatal("deadline and closed statuses changed")
	}
}

// The observer is local to an engine instance and has no peer-supplied keys.
func TestNativeStartupClock(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" {
		t.Skip("requires the LinkX native build")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("library failed verification")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	pair, err := (&Engine{local: true}).Start(ctx, true, token(), token(), func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	defer pair.Close()
	for {
		startup := pair.(StartupReporter).Startup()
		if !startup.Valid() || startup.PathMS != 0 || startup.Origin != 0 {
			t.Fatalf("coordinator mistaken for direct peer: %+v", startup)
		}
		if startup.CoordinatorMS > 0 {
			t.Log(startup.Summary())
			return
		}
		if pause(ctx) != nil {
			t.Fatal("missing coordinator milestone")
		}
	}
}

// Optional release benchmark. Keep each instance alive past the 3s STUN
// deadline so subsequent trials exercise the process-local timing hint.
func TestNativeUDPReadiness(t *testing.T) {
	path := os.Getenv("LINKX_TEST_ET_LIBRARY")
	if path == "" || os.Getenv("LINKX_PUBLIC_STUN") != "1" {
		t.Skip("requires native library and STUN opt-in")
	}
	if !load(path, os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("load")
	}
	token := func() string {
		var b [24]byte
		rand.Read(b[:])
		return base64.RawURLEncoding.EncodeToString(b[:])
	}
	for i := 1; i <= 4; i++ {
		t.Run(fmt.Sprintf("instance-%d", i), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			pair, err := (&Engine{}).Start(ctx, false, token(), token(), func(ctx context.Context) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
			if err != nil {
				t.Fatal(err)
			}
			defer pair.Close()
			reporter := pair.(StartupReporter)
			timer := time.NewTimer(4500 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			s := reporter.Startup()
			d := pair.(Reporter).Diagnostics()
			if !s.Valid() || !d.Valid() || s.NATMS == 0 || s.PathMS != 0 || d.UDP == "" {
				t.Fatalf("incomplete UDP result: %+v type=%q", s, d.UDP)
			}
			t.Logf("first UDP observation %d ms, type after 4.5s %s", s.NATMS, d.UDP)
		})
	}
}
