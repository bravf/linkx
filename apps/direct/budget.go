package main

import (
	"context"
	"time"

	"golang.org/x/time/rate"
	"linkx.local/cloud/fair"
)

// Safety ceilings, in payload bytes before compression. Each writer holds at
// most one frame (or one intact datagram). Control and revocation bypass them.
const machineFlows = 512
const deviceFlows = 96
const machineRate = 128 << 20
const deviceRate = 64 << 20

func (l *link) reserve() bool {
	if !l.tryReserve() {
		l.perf.busy.Add(1)
		return false
	}
	return true
}
func (l *link) tryReserve() bool {
	if !l.opens.Allow() {
		return false
	}
	select {
	case l.m.flows <- struct{}{}:
	default:
		return false
	}
	select {
	case l.slots <- struct{}{}:
		return true
	default:
		<-l.m.flows
		return false
	}
}
func (l *link) releaseFlow() { <-l.slots; <-l.m.flows }
func newQueue() *fair.Queue  { return fair.New(rate.NewLimiter(machineRate, 256<<10), machineFlows) }
func (l *link) schedule(ctx context.Context, n int, udp bool) error {
	if n <= 0 {
		return nil
	}
	ttl := 15 * time.Second
	if udp {
		ttl = 100 * time.Millisecond
	}
	deadline, end := context.WithTimeout(ctx, ttl)
	defer end()
	if err := l.upload.WaitN(deadline, n); err != nil {
		return err
	}
	if err := l.m.upload.Wait(deadline, l.peerID, n); err != nil {
		return err
	}
	return deadline.Err()
}
