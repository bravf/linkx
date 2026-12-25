//go:build linkx_et_test && cgo && (darwin || windows)

// Package transportlab contains isolated, loopback-only path fixtures.
package transportlab

import (
	prng "math/rand/v2"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type packet struct {
	to   *net.UDPAddr
	data []byte
	due  time.Time
}
type sim struct {
	drop, large, tx, fail atomic.Int64
	loss                  atomic.Int64
	seed                  int
}

func socket(t *testing.T) *net.UDPConn {
	c, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func (s *sim) start(t *testing.T, delay int) (uint16, uint16) {
	host := socket(t)
	h := host.LocalAddr().(*net.UDPAddr)
	host.Close()
	c := socket(t)
	t.Cleanup(func() { c.Close() })
	c.SetReadBuffer(2 << 20)

	queues := [2]chan packet{make(chan packet, 8192), make(chan packet, 8192)}
	for _, q := range queues {
		go func() {
			for p := range q {
				if wait := time.Until(p.due); wait > 0 {
					time.Sleep(wait)
				}
				if _, e := c.WriteToUDP(p.data, p.to); e != nil {
					s.fail.Add(1)
				}
			}
		}()
	}
	go func() {
		defer close(queues[0])
		defer close(queues[1])
		r := prng.New(prng.NewPCG(uint64(s.seed), 91))
		var client *net.UDPAddr
		var next [2]time.Time
		for {
			var b [4096]byte
			n, from, e := c.ReadFromUDP(b[:])
			if e != nil {
				return
			}
			var to *net.UDPAddr
			dir := 0
			if from.Port == h.Port {
				if client == nil {
					continue
				}
				to = client
				dir = 1
			} else {
				if client == nil {
					client = from
				}
				if client.Port != from.Port {
					continue
				}
				to = h
			}
			now := time.Now()
			if next[dir].Before(now) {
				next[dir] = now
			}
			next[dir] = next[dir].Add(time.Duration(n * 8 * 1000 / 25))
			if dir == 1 && n > 550 && s.loss.Load() >= 0 {
				s.large.Add(1)
				if (s.loss.Load() == 999 && (s.large.Load()%100) < 5) || (s.loss.Load() != 999 && r.IntN(1000) < int(s.loss.Load())) {
					s.drop.Add(1)
					continue
				}
			}
			s.tx.Add(1)
			due := next[dir].Add(time.Duration(delay) * time.Millisecond)
			if dir == 1 && s.loss.Load() == 999 {
				due = due.Add(time.Duration(r.IntN(16)) * time.Millisecond)
			}
			queues[dir] <- packet{to, b[:n], due}
		}
	}()
	return uint16(h.Port), uint16(c.LocalAddr().(*net.UDPAddr).Port)
}

// DatagramPath imposes a 25 Mbps ceiling in both directions. Only large
// datagrams from the host to the visitor are eligible for injected loss.
func DatagramPath(t *testing.T, seed, delay int) (host, visitor uint16, loss func(int), stats func() (int64, int64, int64)) {
	s := &sim{seed: seed}
	s.loss.Store(-1)
	host, visitor = s.start(t, delay)
	return host, visitor, func(n int) { s.loss.Store(int64(n)) }, func() (int64, int64, int64) { return s.drop.Load(), s.large.Load(), s.fail.Load() }
}
