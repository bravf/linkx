package main

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/hashicorp/yamux"

	"net"

	"os"
	"path/filepath"

	"sync/atomic"
	"testing"
	"time"
)

type timeoutFrame struct {
	framed
	failed chan error
}

func (a timeoutFrame) SetWriteDeadline(time.Time) error {
	return a.framed.SetWriteDeadline(time.Now().Add(80 * time.Millisecond))
}
func (a timeoutFrame) Write(p []byte) (int, error) {
	n, e := a.framed.Write(p)
	if e != nil {
		a.failed <- e
	}
	return n, e
}
func TestSlowConsumerReleasesBridge(t *testing.T) {
	a, b := net.Pipe()
	cl, _ := yamux.Client(a, nil)
	srv, _ := yamux.Server(b, nil)
	defer cl.Close()
	defer srv.Close()
	stream, e := cl.Open()
	if e != nil {
		t.Fatal(e)
	}
	r, e := srv.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	x, y := net.Pipe()
	defer y.Close()
	failed := make(chan error, 1)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		bridge(ctx, timeoutFrame{framed{stream}, failed}, x, &atomic.Int64{}, &atomic.Int64{})
		close(done)
	}()
	go y.Write(make([]byte, 600000))
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not stall")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bridge retained slot")
	}
	if _, err := cl.Ping(); err != nil {
		t.Fatal("sibling transport lost", err)
	}
}
func TestJournalClearsAndFlushes(t *testing.T) {
	m := &manager{path: filepath.Join(t.TempDir(), "state")}
	path := m.path + ".events"
	m.eventWriter = newJournal(path)
	for range 300 {
		m.log("a", "before")
	}
	if err := m.clearEvents(); err != nil {
		t.Fatal(err)
	}
	m.logs = nil
	for range 400 {
		m.log("a", "after")
	}
	m.eventWriter.close()
	b, e := os.ReadFile(path)
	var data []record
	if e != nil || json.Unmarshal(b, &data) != nil || len(data) != 200 || bytes.Contains(b, []byte("before")) {
		t.Fatal("journal order", e)
	}
}

// Real TCP stacks exchange delayed IPv4 packets. Loss is deterministic;
// retransmission is performed by TCP, never by LinkX replaying a request.
