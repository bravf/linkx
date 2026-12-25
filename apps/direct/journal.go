package main

import "time"

// Single writer. Snapshots are immutable (log prepends into a fresh array).
// Only clear/shutdown wait for durability. No worker needs the manager lock.
type journalEntry struct {
	data []record
	ack  chan error
}
type eventJournal struct {
	queue chan journalEntry
	done  chan struct{}
}

func newJournal(path string) *eventJournal {
	j := &eventJournal{make(chan journalEntry, 1), make(chan struct{})}
	go func() {
		defer close(j.done)
		for e := range j.queue {
			if e.ack == nil {
				timer := time.NewTimer(80 * time.Millisecond)
			gather:
				for {
					select {
					case next, ok := <-j.queue:
						if !ok {
							break gather
						}
						e = next
						if e.ack != nil {
							break gather
						}
					case <-timer.C:
						break gather
					}
				}
				timer.Stop()
			}
			err := writePrivate(path, e.data)
			if e.ack != nil {
				e.ack <- err
			}
		}
	}()
	return j
}
func (j *eventJournal) offer(data []record) {
	select {
	case j.queue <- journalEntry{data, nil}:
		return
	default:
	}
	select {
	case <-j.queue:
	default:
	}
	j.queue <- journalEntry{data, nil}
}
func (j *eventJournal) close() { close(j.queue); <-j.done }
func (m *manager) clearEvents() error {
	if m.eventWriter == nil {
		return writePrivate(m.path+".events", []record{})
	}
	ack := make(chan error, 1)
	m.eventWriter.queue <- journalEntry{[]record{}, ack}
	return <-ack
}
