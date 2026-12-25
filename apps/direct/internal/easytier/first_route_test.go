package easytier

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestFirstRouteScheduling(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name                                      string
		age, pathAt, secondAt, cancelAt, expected time.Duration
		unavailable                               bool
	}{
		{"ready", 0, 0, -1, -1, 0, false},
		{"staggered", 0, 1526 * ms, -1, -1, 1560 * ms, false},
		{"manual", 0, -1, 1950 * ms, -1, 2080 * ms, false},
		{"coordinator only", 0, -1, -1, -1, 2400 * ms, false},
		{"already waiting", 2100 * ms, -1, -1, -1, 300 * ms, false},
		{"old instance", 4000 * ms, -1, -1, -1, 0, false},
		{"unavailable", 0, -1, -1, -1, 0, true},
		{"stopped", 0, -1, -1, 515 * ms, 515 * ms, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelAt >= 0 {
					time.AfterFunc(tc.cancelAt, cancel)
				}
				reads, lists := 0, 0
				err := waitFirstRoute(ctx, start.Add(-tc.age), func() Startup {
					reads++
					if tc.pathAt >= 0 && time.Since(start) >= tc.pathAt {
						return Startup{PathMS: 1, Origin: 1}
					}
					return Startup{CoordinatorMS: 1}
				}, func() int {
					lists++
					if tc.unavailable {
						return -1
					}
					if tc.secondAt >= 0 && time.Since(start) >= tc.secondAt {
						return 2
					}
					return 1
				})
				if time.Since(start) != tc.expected || (err == context.Canceled) != (tc.cancelAt >= 0) || reads > 61 || lists > 16 {
					t.Fatalf("elapsed=%v err=%v reads=%d lists=%d", time.Since(start), err, reads, lists)
				}
			})
		})
	}
}
