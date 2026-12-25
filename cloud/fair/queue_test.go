package fair

import (
	"context"
	"fmt"
	"golang.org/x/time/rate"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestFairBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const bandwidth = 1 << 20
		q := New(rate.NewLimiter(bandwidth, 64<<10), 512)
		var totals [30]atomic.Int64
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var wg sync.WaitGroup
		for i := range totals {
			flows := 1
			if i == 0 {
				flows = 20
			}
			for range flows {
				wg.Go(func() {
					key := fmt.Sprint(i)
					size := 16384
					if i%2 == 1 {
						size = 4096
					}
					for q.Wait(ctx, key, size) == nil {
						totals[i].Add(int64(size))
					}
				})
			}
		}
		time.Sleep(30 * time.Second)
		cancel()
		wg.Wait()
		synctest.Wait()
		var sum, squares float64
		for i := range totals {
			x := float64(totals[i].Load())
			sum += x
			squares += x * x
		}
		jain := sum * sum / (30 * squares)
		t.Logf("virtual 30s total %.0f, Jain %.4f, 20 flows %.3fx mean", sum, jain, 30*float64(totals[0].Load())/sum)
		if sum > 30*bandwidth+(64<<10) || sum < 29*bandwidth || jain < 0.90 || float64(totals[0].Load()) > 1.2*sum/30 {
			t.Fail()
		}
	})
}
func TestQueueBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := New(rate.NewLimiter(8192, 8192), 2)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan int, 3)
		if q.Wait(ctx, "p", 8192) != nil {
			t.Fatal()
		}
		for _, n := range []int{8192, 4096, 64} {
			go func() {
				if q.Wait(ctx, "p", n) == nil {
					done <- n
				}
			}()
			synctest.Wait()
		}
		if q.Wait(ctx, "p", 1) != ErrBusy {
			t.Fatal("unbounded")
		}
		for _, n := range []int{8192, 64, 4096} {
			if <-done != n {
				t.Fatal("small frame starved")
			}
		}
		cancel()
		if q.Wait(ctx, "p", 1) != context.Canceled {
			t.Fatal()
		}
	})
}
