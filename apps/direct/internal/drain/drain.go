// Package drain bounds idle time only after a clean, one-way EOF.
package drain

import (
	"context"
	"sync/atomic"
	"time"
)

const Idle = 5 * time.Minute

var origin = time.Now()

type Progress struct{ last atomic.Int64 }

func (p *Progress) Add(n int) {
	if n > 0 {
		p.last.Store(int64(time.Since(origin)))
	}
}

// Only allocate a timer after a clean half-close. A successful write
// advances the monotonic clock without resetting a timer on every packet.
func (p *Progress) Wait(ctx context.Context, done <-chan struct{}, idle time.Duration) {
	start := time.Since(origin)
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-timer.C:
			last := max(start, time.Duration(p.last.Load()))
			left := idle - (time.Since(origin) - last)
			if left <= 0 {
				return
			}
			timer.Reset(left)
		}
	}
}
