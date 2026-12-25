package main

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"linkx.local/direct/internal/adapter"
	"linkx.local/direct/internal/netservice"
	"linkx.local/direct/internal/testnic"
)

// One persistent system listener must allow repeated desktop sessions without
// reusing any adapter, TLS listener, or control state from the prior session.
func TestServiceReopen(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	closed := make(chan struct{}, 3)
	go func() {
		defer close(stopped)
		netservice.Serve(ctx, ln, func(net.Conn) bool { return true }, func(ctx context.Context, args []string) error {
			defer func() { closed <- struct{}{} }()
			return adapter.RunContext(ctx, args, func(ip netip.Addr) (adapter.Adapter, error) {
				d, _, e := testnic.New(ip)
				return testNIC{d}, e
			})
		})
	}()
	defer func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("service did not stop")
		}
	}()
	path := filepath.Join(t.TempDir(), "devices.json")
	for i := 0; i < 3; i++ {
		m, e := loadManager(path, true)
		if e != nil {
			t.Fatal(e)
		}
		m.mu.Lock()
		e = m.startNetwork(func(_ string, args []string) error {
			conn, e := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
			if e != nil {
				return e
			}
			return netservice.Request(conn, args)
		})
		m.mu.Unlock()
		if e != nil {
			t.Fatal(e)
		}
		until := time.Now().Add(5 * time.Second)
		for m.dispatch(input{Action: "state"}).Access.Phase != "ready" {
			if time.Now().After(until) {
				t.Fatal("adapter not ready", i)
			}
			time.Sleep(15 * time.Millisecond)
		}
		if i == 0 {
			m.dispatch(input{Action: "network", Enabled: false})
			m.dispatch(input{Action: "network", Enabled: true})
		}
		if i == 2 {
			cancel()
		}
		m.dispatch(input{Action: "shutdown"})
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("adapter still open", i)
		}
	}
}
