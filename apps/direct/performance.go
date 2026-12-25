package main

import (
	"sync/atomic"
	"time"
)

// Timings contain no service names, destinations, request bodies or IPs.
type timing struct{ total, n atomic.Uint64 }

func (t *timing) record(start time.Time) { t.total.Add(uint64(time.Since(start))); t.n.Add(1) }
func (t *timing) mean() uint64 {
	if n := t.n.Load(); n > 0 {
		return max(1, t.total.Load()/n/uint64(time.Millisecond))
	}
	return 0
}

type performance struct {
	direct, relay, compressed, failures, switches                                   atomic.Uint64
	peerWait, gather                                                                timing
	signaling, ice, relaySetup, engine, connect, verify, open, resolve, dial, first timing
}
type perfReport struct {
	Direct     uint64 `json:"directBytes"`
	Relay      uint64 `json:"relayBytes"`
	Compressed uint64 `json:"compressedFrames"`
	Failures   uint64 `json:"failedOpens"`
	Switches   uint64 `json:"switches"`
	PeerWait   uint64 `json:"peerWaitMS,omitempty"`
	Gather     uint64 `json:"gatherMS,omitempty"`
	Signaling  uint64 `json:"signalMS"`
	ICE        uint64 `json:"iceMS"`
	RelaySetup uint64 `json:"relaySetupMS"`
	Engine     uint64 `json:"engineMS"`
	Connect    uint64 `json:"connectMS"`
	Verify     uint64 `json:"verifyMS"`
	Open       uint64 `json:"openMS"`
	Resolve    uint64 `json:"resolveMS"`
	Dial       uint64 `json:"dialMS"`
	First      uint64 `json:"firstMS"`
	OpenCount  uint64 `json:"openCount"`
}

func (p *performance) report() *perfReport {
	return &perfReport{
		Direct: p.direct.Load(), Relay: p.relay.Load(), Compressed: p.compressed.Load(), Failures: p.failures.Load(), Switches: p.switches.Load(),
		PeerWait: p.peerWait.mean(), Gather: p.gather.mean(), Signaling: p.signaling.mean(), ICE: p.ice.mean(), RelaySetup: p.relaySetup.mean(), Engine: p.engine.mean(), Connect: p.connect.mean(), Verify: p.verify.mean(),
		Open: p.open.mean(), Resolve: p.resolve.mean(), Dial: p.dial.mean(), First: p.first.mean(), OpenCount: p.open.n.Load(),
	}
}

// Observe the selected path below compression, above framing. Exclude
// control traffic, service labels, acknowledgements and empty FINs.
type metered struct {
	channel
	p     *performance
	bytes *atomic.Uint64
	start time.Time // only the reading goroutine consumes this timestamp
}

func (p *performance) wrap(c channel, start time.Time) *metered {
	v := &p.direct
	if onRelay(c) {
		v = &p.relay
	}
	return &metered{c, p, v, start}
}
func (c *metered) count(b []byte, n int) {
	if n <= 1 || n > len(b) {
		return
	}
	if b[0] == 2 {
		c.p.compressed.Add(1)
	}
	c.bytes.Add(uint64(n - 1))
}
func (c *metered) Read(b []byte) (int, error) {
	n, e := c.channel.Read(b)
	if e == nil {
		c.count(b, n)
		if n > 1 && !c.start.IsZero() {
			c.p.first.record(c.start)
			c.start = time.Time{}
		}
	}
	return n, e
}
func (c *metered) Write(b []byte) (int, error) {
	n, e := c.channel.Write(b)
	if e == nil {
		c.count(b, n)
	}
	return n, e
}
