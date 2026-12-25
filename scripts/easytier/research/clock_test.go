//go:build cgo && (darwin || windows)

// Load via go test -overlay only. A private coordinator with two isolated
// endpoints can exchange control traffic but has no direct data path.
package easytier

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net"
	"os"
	"testing"
	"time"
)

func TestLinkXRetryClock(t *testing.T) {
	if !load(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA")) {
		t.Fatal("expected verified native library")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token := func() string { var b [24]byte; rand.Read(b[:]); return base64.RawURLEncoding.EncodeToString(b[:]) }
	name, secret := token(), token()
	pending := make(chan net.Conn)
	accept := func(ctx context.Context) (net.Conn, error) {
		select {
		case c := <-pending:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	dial := func(ctx context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case pending <- a:
			return b, nil
		case <-ctx.Done():
			a.Close()
			b.Close()
			return nil, ctx.Err()
		}
	}
	e := &Engine{local: true}
	host, err := e.Start(ctx, true, name, secret, accept)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	guest, err := e.Start(ctx, false, name, secret, dial)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	start := time.Now()
	run, stop := context.WithTimeout(ctx, 17300*time.Millisecond)
	defer stop()
	done := make(chan bool, 2)
	for _, p := range []Pair{host, guest} {
		go func(p Pair) {
			c, err := p.Connect(run)
			if err == nil {
				c.Close()
			}
			done <- err != nil
		}(p)
	}
	left, right := host.(*assistedPair).Pair.(*instance), guest.(*assistedPair).Pair.(*instance)
	var last [2]uint32
	for run.Err() == nil {
		current := [2]uint32{left.attempts.Load(), right.attempts.Load()}
		if current != last {
			t.Logf("%v: accept=%d dial=%d", time.Since(start).Round(time.Millisecond), current[0], current[1])
			last = current
		}
		time.Sleep(10 * time.Millisecond)
	}
	host.Close()
	guest.Close()
	for range 2 {
		if !<-done {
			t.Error("unexpected direct connection")
		}
	}
	if last[0] < 2 || last[1] < 2 {
		t.Fatal("missing retries")
	}
}
