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
	quicFallbacks                                              atomic.Uint64
	networks, recovered, probeMiss, busy, targetErrors, denied atomic.Uint64
	openFailures, labelFailures, responseFailures, unreachable atomic.Uint64
	paths                                                      [2][3]atomic.Uint64
	dropped, compressed, failures, switches                    atomic.Uint64

	signaling, engine, quicSetup, connect, verify, open, resolve, dial, first timing
}
type perfReport struct {
	QUICSetup        uint64    `json:"quicSetupMS,omitempty"`
	QUICFallbacks    uint64    `json:"quicFallbacks"`
	Networks         uint64    `json:"networks"`
	Recovered        uint64    `json:"recovered"`
	ProbeMiss        uint64    `json:"probeMiss"`
	Busy             uint64    `json:"busy"`
	TargetErrors     uint64    `json:"targetErrors"`
	Denied           uint64    `json:"denied"`
	OpenFailures     uint64    `json:"openFailures"`
	LabelFailures    uint64    `json:"labelFailures"`
	ResponseFailures uint64    `json:"responseFailures"`
	Unreachable      uint64    `json:"unreachable"`
	Unknown          uint64    `json:"unknownBytes"`
	Dropped          uint64    `json:"udpDrops"`
	Incoming         [3]uint64 `json:"incomingBytes"`
	Outgoing         [3]uint64 `json:"outgoingBytes"`
	Direct           uint64    `json:"directBytes"`
	Relay            uint64    `json:"relayBytes"`
	Compressed       uint64    `json:"compressedFrames"`
	Failures         uint64    `json:"failedOpens"`
	Switches         uint64    `json:"switches"`

	Signaling uint64 `json:"signalMS"`

	Engine    uint64 `json:"engineMS"`
	Connect   uint64 `json:"connectMS"`
	Verify    uint64 `json:"verifyMS"`
	Open      uint64 `json:"openMS"`
	Resolve   uint64 `json:"resolveMS"`
	Dial      uint64 `json:"dialMS"`
	First     uint64 `json:"firstMS"`
	OpenCount uint64 `json:"openCount"`
}

func (p *performance) report() *perfReport {
	r := &perfReport{
		QUICSetup: p.quicSetup.mean(), QUICFallbacks: p.quicFallbacks.Load(),
		Networks: p.networks.Load(), Recovered: p.recovered.Load(), ProbeMiss: p.probeMiss.Load(),
		Busy: p.busy.Load(), TargetErrors: p.targetErrors.Load(), Denied: p.denied.Load(),
		OpenFailures: p.openFailures.Load(), LabelFailures: p.labelFailures.Load(), ResponseFailures: p.responseFailures.Load(), Unreachable: p.unreachable.Load(),
		Compressed: p.compressed.Load(), Failures: p.failures.Load(), Switches: p.switches.Load(),
		Signaling: p.signaling.mean(), Engine: p.engine.mean(), Connect: p.connect.mean(), Verify: p.verify.mean(),
		Open: p.open.mean(), Resolve: p.resolve.mean(), Dial: p.dial.mean(), First: p.first.mean(), OpenCount: p.open.n.Load(), Dropped: p.dropped.Load(),
	}
	for i := range r.Incoming {
		r.Incoming[i] = p.paths[0][i].Load()
		r.Outgoing[i] = p.paths[1][i].Load()
	}
	r.Direct = r.Incoming[0] + r.Outgoing[0]
	r.Relay = r.Incoming[1] + r.Outgoing[1]
	r.Unknown = r.Incoming[2] + r.Outgoing[2]
	return r
}

// Observe the selected path below compression, above framing. Exclude
// control traffic, service labels, acknowledgements and empty FINs.
type metered struct {
	channel
	p       *performance
	network *demandNetwork
	start   time.Time // only the reading goroutine consumes this timestamp
}

func (p *performance) wrap(c channel, start time.Time) *metered {
	return &metered{c, p, networkOf(c), start}
}
func (c *metered) count(b []byte, n int) {
	if n <= 1 || n > len(b) {
		return
	}
	if b[0] == 2 {
		c.p.compressed.Add(1)
	}
	c.p.add(c.network, uint64(n-1))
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

// Direction denotes who admitted the network. Sample the latest observed
// native path on completion of every successful frame/datagram.
func (p *performance) add(n *demandNetwork, size uint64) {
	var path string
	side := 1
	if n != nil {
		path = n.route()
		if n.host {
			side = 0
		}
	}
	k := 2
	switch path {
	case "direct":
		k = 0
	case "relay":
		k = 1
	}
	p.paths[side][k].Add(size)
}
