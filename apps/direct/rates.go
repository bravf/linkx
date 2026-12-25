package main

import "time"

// Local desktop only. Snapshot the application counters at most once per
// second, independently of the number of UI requests. Protected by manager.mu.
type rateSample struct {
	at               time.Time
	tx, rx, up, down int64
}

func (s *rateSample) sample(now time.Time, tx, rx int64) (int64, int64) {
	dt := now.Sub(s.at)
	if s.at.IsZero() || dt > 5*time.Second || tx < s.tx || rx < s.rx {
		*s = rateSample{at: now, tx: tx, rx: rx}
	} else if dt >= time.Second {
		s.up = int64(float64(tx-s.tx) / dt.Seconds())
		s.down = int64(float64(rx-s.rx) / dt.Seconds())
		s.at, s.tx, s.rx = now, tx, rx
	}
	return s.up, s.down
}
