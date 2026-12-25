package main

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// A delayed first window update makes Accept return a write timeout, even
// though the underlying connection is still alive and can answer pings.
func TestAcceptTimeoutRetiresUnservedSession(t *testing.T) {
	x, y := net.Pipe()
	defer x.Close()
	defer y.Close()
	slow := &delayedPong{Conn: y}
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.LogOutput = io.Discard
	cfg.ConnectionWriteTimeout = 150 * time.Millisecond
	cfg.MaxStreamWindowSize = 1024 * 1024
	server, err := yamux.Server(slow, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := yamux.Client(x, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	m := &manager{links: map[string]*link{}}
	l := m.newLink(true, "", "p")
	defer l.cancel()
	m.links["p"] = l
	l.online = true
	n := l.newDemand(true, "test")
	n.mux = server
	slow.delay.Store(int64(350 * time.Millisecond))
	returned := make(chan struct{})
	go func() { defer close(returned); n.acceptOn(server) }()
	c, err := client.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("accept loop did not observe ACK timeout")
	}
	if !server.IsClosed() {
		rtt, e := client.Ping()
		t.Fatalf("accept loop exited, session still open: ping=%v err=%v", rtt, e)
	}
	if !n.current() {
		t.Fatal("lost the native network")
	}
}
