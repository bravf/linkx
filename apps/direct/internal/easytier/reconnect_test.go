//go:build linkx_et_test && cgo && (darwin || windows)

package easytier

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Exercise complete pair creation, coordinator admission and a byte exchange.
// Use a private network per iteration. Only the initial dial gate differs.
func TestPairReconnectDistribution(t *testing.T) {
	count, _ := strconv.Atoi(os.Getenv("LINKX_PAIR_RUNS"))
	if count < 1 {
		t.Skip("opt in with LINKX_PAIR_RUNS")
	}
	if count > 1000 {
		t.Fatal("invalid count")
	}
	f := Loopback(os.Getenv("LINKX_TEST_ET_LIBRARY"), os.Getenv("LINKX_TEST_ET_SHA"))
	if f == nil {
		t.Fatal("library")
	}
	runtime.GC()
	var start, end runtime.MemStats
	runtime.ReadMemStats(&start)
	var mu sync.Mutex
	var results [2][]int64
	var wg sync.WaitGroup
	var misses [2]int
	workers := make(chan struct{}, 4)
	for i := 0; i < count*2; i++ {
		workers <- struct{}{}
		wg.Go(func() {
			defer func() { <-workers }()
			arm := (i + i/2) % 2
			start := time.Now()
			err := runPair(f, arm == 1)
			elapsed := time.Since(start).Milliseconds()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				misses[arm]++
				t.Errorf("arm=%d trial=%d %v", arm, i, err)
				return
			}
			results[arm] = append(results[arm], elapsed)
		})
	}
	wg.Wait()
	runtime.GC()
	runtime.ReadMemStats(&end)
	t.Logf("heap before=%d after=%d goroutines=%d", start.HeapAlloc, end.HeapAlloc, runtime.NumGoroutine())
	for i, v := range results {
		if len(v) == 0 {
			continue
		}
		slices.Sort(v)
		var sum int64
		for _, n := range v {
			sum += n
		}
		t.Logf("gate=%t successes=%d failed=%d mean=%d p50=%d p95=%d max=%d ms", i == 1, len(v), misses[i], sum/int64(len(v)), v[(len(v)-1)/2], v[(len(v)*95+99)/100-1], v[len(v)-1])
	}
}
func runPair(f *LoopbackFactory, gate bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	token := func() string { b := make([]byte, 24); rand.Read(b); return base64.RawURLEncoding.EncodeToString(b) }
	name, secret := token(), token()
	defer func() { f.mu.Lock(); delete(f.ports, name); f.mu.Unlock() }()
	ch := make(chan net.Conn)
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
	a, e := f.Start(ctx, true, name, secret, accept)
	if e != nil {
		return e
	}
	defer a.Close()
	b, e := f.Start(ctx, false, name, secret, connect)
	if e != nil {
		return e
	}
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		c, e := a.Connect(ctx)
		if e == nil {
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			_, e = c.Write([]byte{17})
		}
		done <- e
	}()
	dial := b
	if !gate {
		dial = b.(*assistedPair).Pair
	}
	c, e := dial.Connect(ctx)
	if e != nil {
		return e
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	var v [1]byte
	if _, e = io.ReadFull(c, v[:]); e != nil || v[0] != 17 {
		return fmt.Errorf("payload %v", e)
	}
	return <-done
}
