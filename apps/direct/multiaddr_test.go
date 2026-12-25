package main

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlternateAddress(t *testing.T) {
	for _, stall := range []bool{false, true} {
		var calls atomic.Int32
		a, b := net.Pipe()
		done := make(chan struct{})
		start := time.Now()
		c, err := raceTargets(t.Context(), &target{next: &target{}}, func(_ target, ctx context.Context) (net.Conn, error) {
			if calls.Add(1) == 1 {
				defer close(done)
				if stall {
					<-ctx.Done()
				}
				return nil, errors.New("no route")
			}
			return a, nil
		})
		if err != nil || c != a || time.Since(start) > time.Second {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("losing dial not canceled")
		}
		c.Close()
		b.Close()
	}
}
