package netservice

import (
	"bytes"
	"context"
	"linkx.local/direct/internal/netipc"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSessionLifecycle(t *testing.T) {
	server, cert, err := netipc.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	args := []string{server.Addr().String(), cert, strings.Repeat("a", 32)}
	for _, allow := range []bool{false, true} {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		running := make(chan struct{})
		go func() {
			defer close(done)
			Serve(ctx, ln, func(net.Conn) bool { return allow }, func(ctx context.Context, session []string) error {
				if session[0] != args[0] || session[1] != args[1] || session[2] != args[2] {
					t.Error("invalid handoff")
				}
				close(running)
				<-ctx.Done()
				return nil
			})
		}()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		err = Request(c, args)
		if (err == nil) != allow {
			cancel()
			t.Fatalf("auth %t, err %v", allow, err)
		}
		if allow {
			select {
			case <-running:
			case <-time.After(time.Second):
				cancel()
				t.Fatal("session did not start")
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("adapter did not stop")
		}
	}
}
func TestRejectMalformedSession(t *testing.T) {
	for _, v := range []string{"", "\x00\x00", "\x10\x01", "\x00\x02[]", "\x00\x03{}", "\x00\x04null"} {
		if _, err := readRequest(bytes.NewBufferString(v)); err == nil {
			t.Fatal("accepted invalid frame")
		}
	}
}
