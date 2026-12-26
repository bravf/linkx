package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"linkx.local/cloud/fabric"
	"linkx.local/direct/internal/easytier"
	"linkx.local/direct/internal/servicequic"
)

const networkIdle = 5 * time.Minute
const networkSetup = 25 * time.Second
const admissionWait = 30 * time.Second

// The grant/lease lifecycle is identical on both stream transports.
type serviceSession interface {
	Accept() (net.Conn, error)
	Close() error
	CloseChan() <-chan struct{}
	IsClosed() bool
	NumStreams() int
}

// Both slots are protected by manager.mu. Never share an instance across
// peers or grant directions, even when addresses and service IDs coincide.
type demandNetwork struct {
	useQUIC                 bool
	offers                  chan socketOffer
	sent                    uint64 // owned by run, one negotiation at a time
	received                uint64 // guarded by manager.mu
	pressure                atomic.Bool
	seedCancel              context.CancelFunc
	parked                  bool
	directSince, peerDirect time.Time
	active                  atomic.Int32
	began                   time.Time
	trace                   nativeTrace
	stats                   easytier.Diagnostics
	startup                 *easytier.Startup
	established             bool
	warm                    bool
	serviceID               string
	generation              uint64
	l                       *link
	host                    bool
	ctx                     context.Context
	cancel                  context.CancelFunc
	request, name, key      string
	ready                   chan struct{}
	mux                     serviceSession
	packets                 easytier.PacketFactory
	refs                    int
	idleSince               time.Time
	path                    atomic.Value // redacted native route for the actual remote endpoint
	rtt                     atomic.Int64
}

func (n *demandNetwork) slot() **demandNetwork {
	if n.host {
		return &n.l.inbound
	}
	return &n.l.outbound
}
func (n *demandNetwork) current() bool {
	l := n.l
	return *n.slot() == n && n.ctx.Err() == nil && l.online && !l.m.stopped && l.m.links[l.peerID] == l
}
func (n *demandNetwork) retire(notify bool) {
	if n == nil || *n.slot() != n {
		return
	}
	if !n.host {
		if n.warm && !n.established {
			n.l.prewarm.retryAt = time.Now().Add(15 * time.Second)
		} else {
			// Never restart a retired live network on the next route refresh.
			n.l.prewarm.attempts = 2
		}
	}
	*n.slot() = nil
	n.cancel()
	if notify && n.l.ctx.Err() == nil {
		kind := "leave-v1"
		if n.host {
			kind = "withdraw-v1"
		}
		n.l.send(message{Kind: kind, ID: n.request})
	}

}
func (l *link) newDemand(host bool, request string) *demandNetwork {
	ctx, cancel := context.WithCancel(l.ctx)
	n := &demandNetwork{offers: make(chan socketOffer, 2), began: time.Now(), l: l, host: host, request: request, ctx: ctx, cancel: cancel, ready: make(chan struct{})}
	*n.slot() = n
	return n
}
func (l *link) canUse(id string, gen uint64) bool {
	i := l.m.peer(l.peerID)
	return l.admitting(time.Now()) && l.ctx.Err() == nil && i >= 0 && !l.m.cfg.RemoteOff && !l.m.cfg.Peers[i].NoAccess && slices.ContainsFunc(l.remote, func(s service) bool { return s.ID == id && s.Generation == gen && gen != 0 })
}

// Setup records travel over the mutually authenticated, ordered control
// channel. Neither side may supply an address, a hostname or a network key.
type socketOffer struct {
	Step  uint64 `json:"step"`
	Value uint16 `json:"value"`
}

func (n *demandNetwork) exchangeOffer(ctx context.Context, value uint16) (uint16, error) {
	kind := "visitor-socket-v1"
	if n.host {
		kind = "host-socket-v1"
	}
	n.sent++
	n.l.send(message{Kind: kind, ID: n.request, Offer: &socketOffer{Step: n.sent, Value: value}})
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case peer := <-n.offers:
		if peer.Step != n.sent {
			return 0, invalidCode
		}
		return peer.Value, nil
	}
}

// Called only after mutual authentication, with the manager lock held.
func (l *link) demandMessage(v message) error {
	if !validKey(v.ID) {
		return invalidCode
	}
	switch v.Kind {
	case "host-socket-v1", "visitor-socket-v1":
		n := l.inbound
		if v.Kind == "host-socket-v1" {
			n = l.outbound
		}
		if n == nil || n.request != v.ID {
			return nil
		}
		if !n.useQUIC || v.Offer == nil || v.Offer.Step != n.received+1 {
			return invalidCode
		}
		select {
		case n.offers <- *v.Offer:
			n.received++
		default:
			return invalidCode
		}
	case "wake-v1":
		g := l.grants[v.Key]
		if !l.admitting(time.Now()) || g == nil || g.ctx.Err() != nil || v.Name != strconv.FormatUint(g.generation, 10) || l.inbound != nil {
			l.send(message{Kind: "withdraw-v1", ID: v.ID})
			return nil
		}
		name := mac(l.sessionKeys.name, []byte("network/"+l.m.cfg.Self.ID+"/"+v.ID))
		key, err := randomID()
		if err != nil {
			return err
		}
		n := l.newDemand(true, v.ID)
		n.useQUIC = v.QUIC
		n.name, n.key = name, key
		go n.run(g)
	case "admit-v1":
		n := l.outbound
		if n == nil || n.request != v.ID {
			return nil
		}
		if n.name != "" || v.Name != mac(l.sessionKeys.name, []byte("network/"+l.peerID+"/"+v.ID)) || !validKey(v.Key) {
			return invalidCode
		}
		n.useQUIC = v.QUIC
		n.name, n.key = v.Name, v.Key
		go n.run(nil)
	case "withdraw-v1":
		if n := l.outbound; n != nil && n.request == v.ID {
			n.retire(false)
		}
	case "leave-v1":
		if n := l.inbound; n != nil && n.request == v.ID {
			n.retire(false)
		}
	default:
		return invalidCode
	}
	return nil
}
func (n *demandNetwork) exchange(ctx context.Context) (net.Conn, error) {
	m := n.l.m
	for {
		m.mu.Lock()
		wait := n.parked
		m.mu.Unlock()
		if !wait {
			break
		}
		select {
		case <-n.ctx.Done():
			return nil, net.ErrClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	id, e := m.credentials()
	if e != nil {
		return nil, e
	}
	c, e := fabric.DialSeed(ctx, m.api, id, n.l.peerID, n.name, func() { n.pressure.Store(true) })
	if e != nil {
		return nil, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.parked || !n.current() {
		c.CloseNow()
		return nil, net.ErrClosed
	}
	if n.seedCancel != nil {
		n.seedCancel()
	}
	life, stop := context.WithCancel(n.ctx)
	n.seedCancel = stop
	return websocket.NetConn(life, c, websocket.MessageBinary), nil
}
func (n *demandNetwork) run(granted *grant) {
	l := n.l
	m := l.m
	reason := "等待建网名额超时"
	defer func() {
		m.mu.Lock()
		if n.current() {
			m.log(l.name(), "服务网络退出 · "+reason)
			if !n.warm {
				l.pathFailure = "服务通道已断开，下次访问将重新连接"
			}
			n.retire(true)
		}
		m.mu.Unlock()
	}()
	// Reserve capacity before the visitor starts its native connector.
	// Use separate directional queues so two busy hosts cannot wait on one another.
	slots := m.joinSlots
	if n.host {
		slots = m.hostSlots
	}
	queued, done := context.WithTimeout(n.ctx, admissionWait)
	select {
	case slots <- struct{}{}:
	case <-queued.Done():
		done()
		return
	}
	done()
	release := sync.OnceFunc(func() { <-slots })
	defer release()
	reason = "原共享授权已变化或同步未就绪"
	m.mu.Lock()
	valid := n.current() && l.admitting(time.Now())
	if n.host {
		valid = valid && granted != nil && granted.ctx.Err() == nil && l.grants[granted.svc.ID] == granted
		if valid {
			l.send(message{Kind: "admit-v1", QUIC: n.useQUIC, ID: n.request, Name: n.name, Key: n.key})
		}
	} else {
		valid = valid && l.canUse(n.serviceID, n.generation)
		if valid && n.warm {
			s, ok := m.network.warmService(l, n.serviceID)
			valid = ok && s.Generation == n.generation
		}
	}
	m.mu.Unlock()
	if !valid {
		return
	}
	reason = "启动独立网络失败"
	ctx, cancel := context.WithTimeout(n.ctx, networkSetup)
	defer cancel()
	begin := time.Now()
	factory := m.engine
	pair, err := factory.Start(ctx, n.host, n.name, n.key, n.exchange)
	l.perf.engine.record(begin)
	if err != nil {
		return
	}
	closePair := sync.OnceFunc(pair.Close)
	defer closePair()
	stop := context.AfterFunc(n.ctx, closePair)
	defer stop()
	n.packets, _ = pair.(easytier.PacketFactory)
	l.perf.networks.Add(1)
	// Own one native network across authenticated transport generations.
	// Only initial admission holds a slot. Recovery is serial and bounded.
	var recent []time.Time
	for {
		mux, raw, why := n.authenticate(ctx, pair)
		cancel()
		if mux == nil {
			reason = why
			return
		}
		release()
		m.mu.Lock()
		if !n.current() {
			m.mu.Unlock()
			if raw != nil {
				raw.Close()
			}
			mux.Close()
			return
		}
		n.mux = mux
		n.idleSince = time.Now()
		l.pathFailure = ""
		if n.established {
			l.perf.recovered.Add(1)
			m.log(l.name(), "已在原网络恢复业务通道")
		} else {
			n.established = true
			m.log(l.name(), "独立服务通道已就绪")
		}
		close(n.ready)
		m.mu.Unlock()
		if n.host {
			go n.acceptOn(mux)
		}
		cause := n.monitor(pair, mux)
		reason = cause.label()
		m.mu.Lock()
		n.mux = nil
		n.ready = make(chan struct{})
		n.parked = false
		n.rtt.Store(0)
		repair := n.current()
		if repair {
			l.lastDrop = string(cause)
			l.drops++
			now := time.Now()
			recent = slices.DeleteFunc(recent, func(t time.Time) bool { return now.Sub(t) > time.Minute })
			if len(recent) >= 3 {
				repair = false
				reason = "一分钟内多次断开 · " + reason
			} else {
				recent = append(recent, now)
				m.log(l.name(), "在原网络恢复业务通道 · "+reason)
			}
		}
		m.mu.Unlock()
		// Unblock stalled TLS reads and writes before joining yamux.
		if raw != nil {
			raw.Close()
		}
		mux.Close()
		if !repair {
			return
		}
		ctx, cancel = context.WithTimeout(n.ctx, networkSetup)
	}
}

func (n *demandNetwork) authenticate(ctx context.Context, pair easytier.Pair) (serviceSession, net.Conn, string) {
	l := n.l
	begin := time.Now()
	l.m.mu.Lock()
	cfg := peerTLS(l.sessionKeys.local, l.sessionKeys.remote)
	l.m.mu.Unlock()
	if n.useQUIC {
		q, err := servicequic.Establish(ctx, n.host, n.packets, cfg, deviceFlows, func(v uint16) (uint16, error) { return n.exchangeOffer(ctx, v) })
		l.perf.quicSetup.record(begin)
		if err != nil || ctx.Err() != nil {
			if q != nil {
				q.Close()
			}
			return nil, nil, "业务传输协商中断"
		}
		if q != nil {
			n.rtt.Store(max(1, q.RTT().Milliseconds()))
			return q, nil, ""
		}
		l.perf.quicFallbacks.Add(1)
		l.event("虚拟数据报通道未就绪，已协商使用加密 TCP")
		begin = time.Now()
	}
	raw, err := pair.Connect(ctx)
	l.perf.connect.record(begin)
	if err != nil {
		return nil, nil, "原生流连接失败"
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	begin = time.Now()
	cfg.NextProtos = []string{"linkx-service-v5"}
	var secure *tls.Conn
	if n.host {
		secure = tls.Server(raw, cfg)
	} else {
		secure = tls.Client(raw, cfg)
	}
	if secure.HandshakeContext(ctx) != nil || secure.ConnectionState().NegotiatedProtocol != "linkx-service-v5" {
		raw.Close()
		return nil, nil, "业务身份验证失败"
	}
	opts := yamux.DefaultConfig()
	opts.LogOutput = io.Discard
	opts.EnableKeepAlive = false
	opts.AcceptBacklog = deviceFlows
	opts.MaxStreamWindowSize = 1024 * 1024
	opts.ConnectionWriteTimeout = 6 * time.Second
	opts.StreamOpenTimeout = 15 * time.Second
	opts.StreamCloseTimeout = 10 * time.Second
	var mux *yamux.Session
	if n.host {
		mux, err = yamux.Server(secure, opts)
	} else {
		mux, err = yamux.Client(secure, opts)
	}
	if err != nil {
		raw.Close()
		return nil, nil, "初始化业务通道失败"
	}
	elapsed, err := mux.Ping()
	if err != nil || !stop() || ctx.Err() != nil {
		raw.Close()
		mux.Close()
		return nil, nil, "业务往返验证失败"
	}
	n.rtt.Store(max(1, elapsed.Milliseconds()))
	l.perf.verify.record(begin)
	return mux, raw, ""
}

type dropReason string

func (r dropReason) label() string {
	switch r {
	case "closed":
		return "业务会话关闭"
	case "timeout":
		return "心跳超时后复核失败"
	case "io":
		return "心跳连接中断"
	}
	return "已停止"
}
func (n *demandNetwork) monitor(pair easytier.Pair, mux serviceSession) dropReason {
	l := n.l
	m := l.m
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	n.sample(pair)
	for {
		select {
		case <-n.ctx.Done():
			return ""
		case <-mux.CloseChan():
			return "closed"
		case <-tick.C:
			n.sample(pair)
			m.mu.Lock()
			now := time.Now()
			if n.current() && n.maintainSeed(now, mux.NumStreams()) {
				why := "空闲回收"
				if n.route() == "relay" || now.Sub(n.idleSince) < networkIdle {
					l.prewarm.yielded = true
					why = "引导容量紧张，释放空闲网络"
				}
				m.log(l.name(), why)
				n.retire(true)
			}
			m.mu.Unlock()
			if n.ctx.Err() != nil {
				return ""
			}
			if q, ok := mux.(*servicequic.Session); ok {
				n.rtt.Store(max(1, q.RTT().Milliseconds()))
				continue
			}
			tcp := mux.(*yamux.Session)
			elapsed, e := tcp.Ping()
			if errors.Is(e, yamux.ErrTimeout) || errors.Is(e, yamux.ErrConnectionWriteTimeout) {
				l.perf.probeMiss.Add(1)
				if n.ctx.Err() != nil {
					return ""
				}
				elapsed, e = tcp.Ping()
				if e != nil {
					return "timeout"
				}
				l.event("心跳延迟，复核成功，保留业务通道")
			} else if e != nil {
				return "io"
			}
			n.rtt.Store(max(1, elapsed.Milliseconds()))
		}
	}
}
func (n *demandNetwork) expired(now time.Time, streams int) bool {
	if streams > 0 || n.refs > 0 || n.idleSince.IsZero() {
		n.idleSince = now
		return false
	}
	return now.Sub(n.idleSince) >= networkIdle
}
func (n *demandNetwork) route() string { v, _ := n.path.Load().(string); return v }
func (n *demandNetwork) sample(pair easytier.Pair) {
	source, ok := pair.(interface{ TargetPath() string })
	if !ok {
		return
	}
	path := source.TargetPath()
	var d easytier.Diagnostics
	if source, ok := pair.(easytier.Reporter); ok {
		d = source.Diagnostics()
	}
	var startup easytier.Startup
	var events easytier.Events
	if s, ok := pair.(easytier.StartupReporter); ok {
		startup = s.Startup()
	}
	if s, ok := pair.(easytier.EventReporter); ok {
		events = s.Events()
	}
	l := n.l
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if !n.current() {
		return
	}
	if startup.Valid() && startup != (easytier.Startup{}) {
		n.startup = &startup
	}
	n.trace.Events = events
	if d.Valid() {
		n.trace.record(d, time.Since(n.began))
		n.stats = d
	}
	if path == n.route() {
		return
	}
	if path != "" {
		if path == "direct" && n.trace.DirectMS == 0 {
			n.trace.DirectMS = time.Since(n.began).Milliseconds()
		}
		if path == "direct" && l.directMS == 0 {
			l.directMS = time.Since(l.started).Milliseconds()
		}
		if n.route() != "" {
			l.perf.switches.Add(1)
		}
		l.m.log(l.name(), map[string]string{"direct": "服务路径 · 直连", "relay": "服务路径 · 云端中继"}[path])
	}
	// Do not count a healthy relay's lifetime against the timeout for an
	// unknown path, or immediately evict a path on transition.
	n.idleSince = time.Now()
	n.path.Store(path)
	n.directSince = time.Time{}
	if path == "direct" {
		n.directSince = time.Now()
	} else {
		n.parked = false
	}
}

// One service stream owns one lease, including the lifetime of a UDP
// mapping. The lease is released once, even on concurrent cancellation.
type demandConn struct {
	generation uint64
	net.Conn
	network *demandNetwork
	once    sync.Once
}

func (c *demandConn) Close() error {
	c.once.Do(func() { c.Conn.Close(); c.network.release() })
	return nil
}
func (n *demandNetwork) release() {
	n.l.m.mu.Lock()
	defer n.l.m.mu.Unlock()
	n.refs--
	n.idleSince = time.Now()
}
func (n *demandNetwork) accept() { n.acceptOn(n.mux) }
func (n *demandNetwork) acceptOn(mux serviceSession) {
	// Accept sends a window update before handing us the stream. A write
	// timeout can leave the session responsive to Ping with no acceptor.
	// Retire exactly this generation so monitor can recover on the same pair.
	defer mux.Close()
	for {
		c, err := mux.Accept()
		if err != nil {
			if !mux.IsClosed() {
				m := n.l.m
				m.mu.Lock()
				if n.current() && n.mux == mux {
					reason := "接收新业务流失败"
					if errors.Is(err, yamux.ErrConnectionWriteTimeout) {
						reason = "接收新业务流时写入确认超时"
					}
					m.log(n.l.name(), reason+"，正在关闭本次业务会话")
				}
				m.mu.Unlock()
			}
			return
		}
		if !n.l.reserve() {
			c.Close()
			continue
		}
		n.l.m.mu.Lock()
		if !n.current() || n.mux != mux {
			n.l.m.mu.Unlock()
			n.l.releaseFlow()
			c.Close()
			return
		}
		n.refs++
		n.l.m.mu.Unlock()
		go func() {
			defer n.l.releaseFlow()
			f := framed{&demandConn{Conn: c, network: n}}
			defer f.Close()
			f.SetReadDeadline(time.Now().Add(6 * time.Second))
			var label [352]byte
			size, err := f.Read(label[:])
			if err != nil {
				return
			}
			f.SetReadDeadline(time.Time{})
			revision, body, ok := strings.Cut(string(label[:size]), "/")
			gen, err := strconv.ParseUint(revision, 10, 64)
			if !ok || err != nil || gen == 0 {
				return
			}
			f.Conn.(*demandConn).generation = gen
			id, request, valid := parseStream(body)
			if !valid {
				return
			}
			n.l.m.mu.Lock()
			current := n.current() && n.mux == mux
			n.l.m.mu.Unlock()
			if current {
				n.l.serve(id, request, f)
			}
		}()
	}
}
func (l *link) openDemand(parent context.Context, id string, gen uint64) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, networkSetup+admissionWait)
	defer cancel()
	m := l.m
	m.mu.Lock()
	if !l.canUse(id, gen) || ctx.Err() != nil {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	n := l.outbound
	if n == nil {
		var e error
		n, e = l.requestNetwork(id, gen)
		if e != nil {
			m.mu.Unlock()
			return nil, e
		}
	}
	n.warm = false
	n.refs++
	m.mu.Unlock()
	success := false
	defer func() {
		if !success {
			m.mu.Lock()
			n.refs--
			if n.refs == 0 && n.mux == nil && !n.established && n.current() {
				if ctx.Err() == context.DeadlineExceeded {
					l.pathFailure = "建立服务通道超时，请重试"
				}
				n.retire(true)
			}
			m.mu.Unlock()
		}
	}()
	// No request bytes have been sent. Wait through a generation change,
	// but never replay an application stream once it leaves this function.
	for {
		m.mu.Lock()
		ready := n.ready
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-n.ctx.Done():
			return nil, net.ErrClosed
		case <-ready:
		}
		m.mu.Lock()
		active := n.current() && l.canUse(id, gen)
		mux := n.mux
		m.mu.Unlock()
		if !active {
			return nil, net.ErrClosed
		}
		if mux == nil {
			continue
		}
		var c net.Conn
		var err error
		if q, ok := mux.(*servicequic.Session); ok {
			c, err = q.OpenContext(ctx)
		} else {
			c, err = openMux(ctx, mux.(*yamux.Session))
		}
		m.mu.Lock()
		valid := n.current() && l.canUse(id, gen) && ctx.Err() == nil
		changed := n.mux != mux
		m.mu.Unlock()
		if !valid || changed || err != nil {
			if c != nil {
				c.Close()
			}
			if !valid {
				return nil, net.ErrClosed
			}
			if changed {
				continue
			}
			if mux.IsClosed() {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-n.ctx.Done():
					return nil, net.ErrClosed
				case <-time.After(25 * time.Millisecond):
				}
				continue
			}
			return nil, err
		}
		success = true
		return &demandConn{Conn: c, network: n}, nil
	}
}

func networkOf(c channel) *demandNetwork {
	if f, ok := c.(framed); ok {
		if d, ok := f.Conn.(*demandConn); ok {
			return d.network
		}
	}
	return nil
}

// The control socket is not evidence of a business path. Report both
// directions conservatively when an upload and a download use different routes.
func (l *link) demandStatus() (string, int64) {
	path := "idle"
	var latency int64
	for _, n := range []*demandNetwork{l.outbound, l.inbound} {
		if n == nil || !n.current() {
			continue
		}
		if n.mux == nil {
			return "joining", 0
		}
		p := n.route()
		if p == "" {
			return "unknown", 0
		}
		if path != "idle" && path != p {
			return "mixed", 0
		}
		path = p
		latency = max(latency, n.rtt.Load())
	}
	return path, latency
}

func (n *demandNetwork) observePeer(id string, now time.Time) {
	if n == nil {
		return
	}
	if id == n.request && id != "" {
		n.peerDirect = now
	} else {
		n.peerDirect = time.Time{}
		n.parked = false
	}
}

// Called under manager.mu. Only the visitor retires an idle room, serialized
// with new outbound reservations. For confirmed direct networks release only the
// bootstrap socket, after both authenticated endpoints agree on this network.
// The adapter reconnects automatically on path loss or a stale peer report.
func (n *demandNetwork) maintainSeed(now time.Time, streams int) bool {
	pressure := n.pressure.Swap(false)
	if n.route() == "direct" && !n.peerDirect.IsZero() && now.Sub(n.peerDirect) <= 12*time.Second {
		// Direct time never counts against the idle relay budget. Start a
		// fresh window if either endpoint loses the confirmed path.
		n.idleSince = time.Time{}
		if pressure && !n.parked && !n.directSince.IsZero() && now.Sub(n.directSince) >= 6*time.Second && n.seedCancel != nil {
			n.parked = true
			n.seedCancel()
		}
		return false
	}
	n.parked = false
	if !n.host && n.expired(now, streams) && n.route() != "relay" {
		return true
	}
	return pressure && !n.host && streams == 0 && n.refs == 0 && now.Sub(n.idleSince) >= 3*time.Second
}
