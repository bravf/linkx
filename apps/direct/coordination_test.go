package main

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"linkx.local/direct/internal/easytier"
)

type recoveryFactory struct {
	calls    atomic.Int32
	rejoined chan struct{}
}

func (f *recoveryFactory) Start(_ context.Context, _ bool, _, _ string, _ easytier.Exchange) (easytier.Pair, error) {
	switch f.calls.Add(1) {
	case 1:
		return nil, easytier.ErrLocalJoin
	case 2:
		return &recoveryPair{}, nil
	default:
		return &recoveryPair{ready: f.rejoined}, nil
	}
}

type recoveryPair struct{ ready chan struct{} }

func (p *recoveryPair) Connect(ctx context.Context) (net.Conn, error) {
	if p.ready == nil {
		return nil, easytier.ErrCoordination
	}
	close(p.ready)
	<-ctx.Done()
	return nil, ctx.Err()
}
func (*recoveryPair) Close() {}

func TestAutoRecoveryKeepsRelay(t *testing.T) {
	m := &manager{path: filepath.Join(t.TempDir(), "state")}
	l := m.newLink(true, "", "", "peer")
	m.links = map[string]*link{"peer": l}
	l.online = true
	defer l.cancel()
	a, b := net.Pipe()
	var err error
	l.mux, err = yamux.Server(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.mux.Close()
	peer, err := yamux.Client(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	out, err := l.openService()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	in, err := peer.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	f := &recoveryFactory{rejoined: make(chan struct{})}
	u := &upgrade{engine: f}
	done := make(chan struct{})
	go func() { defer close(done); l.maintainPath(u) }()
	defer func() { l.cancel(); <-done }()
	select {
	case <-f.rejoined:
	case <-time.After(8 * time.Second):
		t.Fatal("no automatic restart")
	}
	m.mu.Lock()
	report, failure := l.localReport(), l.pathFailure
	m.mu.Unlock()
	if report.Restarts != 2 || report.Stage != "stream" || failure != "" {
		t.Fatal(report, failure)
	}
	in.SetReadDeadline(time.Now().Add(time.Second))
	out.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := out.Write([]byte("alive")); err != nil {
		t.Fatal(err)
	}
	var buf [5]byte
	if _, err := io.ReadFull(in, buf[:]); err != nil || string(buf[:]) != "alive" {
		t.Fatal("relay interrupted", err)
	}
}
