package signaling

import (
	"context"
	"golang.org/x/time/rate"
	"sync"
)

// One queue per pair, independent of the number of its open data sockets.
// Charge in bounded quanta. Primary sockets get the next turn for short
// control messages, but cannot monopolize the queue. No payload inspection.
type transfer struct {
	ctx       context.Context
	remaining int
	primary   bool
	done      chan error
}
type pairQueue struct {
	key     *rate.Limiter
	pending []*transfer
}
type fairQueue struct {
	mu          sync.Mutex
	pairs       []*pairQueue
	running     bool
	lastPrimary bool
}

const quantum = 4096

func (q *fairQueue) enqueue(key *rate.Limiter, r *transfer) {
	for _, p := range q.pairs {
		if p.key == key {
			p.pending = append(p.pending, r)
			return
		}
	}
	q.pairs = append(q.pairs, &pairQueue{key, []*transfer{r}})
}
func (q *fairQueue) pop() (*rate.Limiter, *transfer) {
	i, j := 0, 0
	if !q.lastPrimary {
	find:
		for k, p := range q.pairs {
			for n, r := range p.pending {
				if r.primary && r.remaining <= quantum {
					i, j = k, n
					break find
				}
			}
		}
	}
	p := q.pairs[i]
	q.pairs = append(q.pairs[:i], q.pairs[i+1:]...)
	r := p.pending[j]
	p.pending = append(p.pending[:j], p.pending[j+1:]...)
	if len(p.pending) > 0 {
		q.pairs = append(q.pairs, p)
	}
	q.lastPrimary = r.primary && r.remaining <= quantum
	return p.key, r
}
func (q *fairQueue) run(limit *rate.Limiter) {
	q.mu.Lock()
	for len(q.pairs) > 0 {
		key, r := q.pop()
		n := min(quantum, r.remaining)
		q.mu.Unlock()
		err := limit.WaitN(r.ctx, n)
		q.mu.Lock()
		r.remaining -= n
		if err != nil || r.remaining == 0 {
			r.done <- err
		} else {
			q.enqueue(key, r)
		}
	}
	q.running = false
	q.mu.Unlock()
}
func (h *relayHub) admit(ctx context.Context, r *room, size int) error {
	if err := r.budget.WaitN(ctx, size); err != nil {
		return err
	}
	req := &transfer{ctx, size, !r.data, make(chan error, 1)}
	q := &h.fair
	q.mu.Lock()
	q.enqueue(r.budget, req)
	if !q.running {
		q.running = true
		go q.run(h.bandwidth)
	}
	q.mu.Unlock()
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
