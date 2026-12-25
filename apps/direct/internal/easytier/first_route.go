package easytier

import (
	"context"
	"time"
)

// This is a scheduling hint only. The peer count includes the private
// coordinator. A second live member lets manually configured transports
// proceed even when they do not report a direct-path milestone. An absent
// or late observation must not prevent normal dial/retry or authentication.
const firstRouteBudget = 2400 * time.Millisecond

func waitFirstRoute(ctx context.Context, started time.Time, snapshot func() Startup, members func() int) error {
	left := time.Until(started.Add(firstRouteBudget))
	if left <= 0 {
		return ctx.Err()
	}
	deadline := time.NewTimer(left)
	defer deadline.Stop()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for step := 0; ; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if snapshot().PathMS > 0 {
			return nil
		}
		// Snapshots are atomic counters. Sample the more expensive member
		// list less often, and fall back immediately on an unavailable handle.
		if step%4 == 0 {
			n := members()
			if n < 0 || n >= 2 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return ctx.Err()
		case <-tick.C:
		}
	}
}
