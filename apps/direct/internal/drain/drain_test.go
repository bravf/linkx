package drain

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p Progress
		done := make(chan struct{})
		stop := make(chan struct{})
		go func() { defer close(stop); p.Wait(t.Context(), done, Idle) }()
		synctest.Wait()
		for range 100 {
			time.Sleep(Idle / 3)
			p.Add(1)
			select {
			case <-stop:
				t.Fatal("cut off active stream")
			default:
			}
		}
		time.Sleep(2 * Idle)
		synctest.Wait()
		select {
		case <-stop:
		default:
			t.Fatal("idle did not expire")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		p.Wait(ctx, done, Idle)
		close(done)
		p.Wait(t.Context(), done, Idle)
	})
}
