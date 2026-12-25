package signaling

import (
	"context"
	"time"
)

// One change notification per lookup. Registration and the snapshot are
// serialized with publication; an offer cannot arrive between those steps.
type watchKey struct{ id, kind string }

func (r *Registry) notify(k watchKey) {
	for ch := range r.watch[k] {
		close(ch)
	}
	delete(r.watch, k)
}
func (r *Registry) lookup(ctx context.Context, id, kind string, wait bool) (string, bool) {
	if !wait {
		return r.get(id, kind, time.Now())
	}
	k := watchKey{id, kind}
	r.mu.Lock()
	r.cleanLocked(time.Now())
	p := r.pairs[id]
	current := p.offer
	if kind == "answer" {
		current = p.answer
	}
	if current != "" || r.waiting >= maxPairs*2 || len(r.watch[k]) >= 4 {
		r.mu.Unlock()
		return current, current != ""
	}
	ch := make(chan struct{})
	if r.watch[k] == nil {
		r.watch[k] = make(map[chan struct{}]struct{})
	}
	r.watch[k][ch] = struct{}{}
	r.waiting++
	r.mu.Unlock()
	timer := time.NewTimer(3 * time.Second)
	select {
	case <-ch:
	case <-ctx.Done():
	case <-timer.C:
	}
	timer.Stop()
	r.mu.Lock()
	r.waiting--
	delete(r.watch[k], ch)
	if len(r.watch[k]) == 0 {
		delete(r.watch, k)
	}
	r.mu.Unlock()
	return r.get(id, kind, time.Now())
}
