// Package fair schedules byte grants across identities, without holding payloads
// or blocking the dispatcher on a slow socket. Each flow waits for one grant.
package fair

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

var ErrBusy = errors.New("transfer queue full")

type ticket struct {
	ctx   context.Context
	size  int
	ready chan error
}
type device struct {
	service     uint64
	small, bulk []*ticket
	preferBulk  bool
}
type Queue struct {
	mu              sync.Mutex
	bucket          *rate.Limiter
	peers           map[string]*device
	queued, maximum int
	running         bool
	floor           uint64
}

func New(bucket *rate.Limiter, maximum int) *Queue {
	return &Queue{bucket: bucket, maximum: maximum, peers: make(map[string]*device)}
}

// Small frames may pass queued bulk work within their own peer's share.
// Alternate classes so an endless stream of small requests cannot starve bulk.
func (d *device) next() *ticket {
	list := &d.small
	if len(d.small) == 0 || (d.preferBulk && len(d.bulk) > 0) {
		list = &d.bulk
		d.preferBulk = false
	} else {
		d.preferBulk = true
	}
	t := (*list)[0]
	(*list)[0] = nil
	*list = (*list)[1:]
	return t
}
func (q *Queue) Wait(ctx context.Context, key string, size int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if size < 0 || size > q.bucket.Burst() {
		return ErrBusy
	}
	if size == 0 {
		return nil
	}
	q.mu.Lock()
	if !q.running && q.bucket.AllowN(time.Now(), size) {
		q.mu.Unlock()
		return nil
	}
	if q.queued >= q.maximum {
		q.mu.Unlock()
		return ErrBusy
	}
	d := q.peers[key]
	if d == nil {
		d = &device{service: q.floor}
		q.peers[key] = d
	}
	d.service = max(d.service, q.floor)
	t := &ticket{ctx, size, make(chan error, 1)}
	if size <= 2048 {
		d.small = append(d.small, t)
	} else {
		d.bulk = append(d.bulk, t)
	}
	q.queued++
	if !q.running {
		q.running = true
		go q.run()
	}
	q.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-t.ready:
		return err
	}
}
func (q *Queue) run() {
	q.mu.Lock()
	for q.queued > 0 {
		var chosen *device

		for key, d := range q.peers {
			if len(d.small)+len(d.bulk) == 0 {
				if d.service <= q.floor {
					delete(q.peers, key)
				}
				continue
			}
			if chosen == nil || d.service < chosen.service {
				chosen = d
			}
		}
		q.floor = chosen.service
		t := chosen.next()
		q.queued--

		q.mu.Unlock()
		err := t.ctx.Err()
		if err == nil {
			err = q.bucket.WaitN(t.ctx, t.size)
		}
		q.mu.Lock()
		if err == nil {
			chosen.service += uint64(t.size)
		}
		t.ready <- err
	}
	clear(q.peers)
	q.running = false
	q.floor = 0
	q.mu.Unlock()
}
