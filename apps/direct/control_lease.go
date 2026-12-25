package main

import "time"

// Existing service networks have independent liveness checks and local grant
// contexts. A lost control heartbeat freezes admission, never local revocation.
// Compare wall time too: a sleeping laptop can suspend its monotonic clock.
const controlFresh = 24 * time.Second
const controlLease = 90 * time.Second

func (l *link) controlAge(now time.Time) time.Duration {
	return max(now.Sub(l.lastPong), time.Duration(now.UnixMilli()-l.lastPong.UnixMilli())*time.Millisecond)
}
func (l *link) admitting(now time.Time) bool {
	return l.online && l.resync == "" && (l.lastPong.IsZero() || l.controlAge(now) < controlFresh)
}

// Called under manager.mu. Only a fresh response to our challenge can
// unfreeze new opens. No service payload is ever put on this connection.
func (l *link) controlTick(now time.Time) bool {
	age := l.controlAge(now)
	if age >= controlLease || (!l.online && age >= controlFresh) {
		return false
	}
	if age >= controlFresh && l.resync == "" {
		id, err := randomID()
		if err != nil {
			return false
		}
		l.synced = false
		l.resync = id
		l.note = "授权同步中断，现有连接可继续使用，暂停新访问"
	}
	return true
}
func (l *link) probeControl() {
	v := l.heartbeat()
	l.lastChallenge = v.Stamp
	v.ID = l.resync
	l.send(v)
}
func (l *link) ackControl(v message, now time.Time) {
	if !l.controlTick(now) || v.ID != l.resync || v.Stamp != l.lastChallenge || v.Stamp <= l.lastAck || now.UnixMilli() < v.Stamp || now.UnixMilli()-v.Stamp > 10000 {
		return
	}
	if l.resync != "" {
		if !l.synced {
			return
		}
		l.resync = ""
		l.note = ""
	}
	l.lastAck = v.Stamp
	l.lastPong = now
	l.latency = max(1, now.UnixMilli()-v.Stamp)
}
