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
)

const networkIdle = 5 * time.Minute
const networkSetup = 25 * time.Second
const admissionWait = 30 * time.Second

// Both slots are protected by manager.mu. Never share an instance across
// peers or grant directions, even when addresses and service IDs coincide.
type demandNetwork struct {
	pressure                atomic.Bool
	seedCancel              context.CancelFunc
	parked                  bool
	directSince, peerDirect time.Time
	active                  atomic.Int32
	began                   time.Time
	trace                   nativeTrace
	l                       *link
	host                    bool
	ctx                     context.Context
	cancel                  context.CancelFunc
	request, name, key      string
	ready                   chan struct{}
	mux                     *yamux.Session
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
	n := &demandNetwork{began: time.Now(), l: l, host: host, request: request, ctx: ctx, cancel: cancel, ready: make(chan struct{})}
	*n.slot() = n
	return n
}
func (l *link) canUse(id string, gen uint64) bool {
	i := l.m.peer(l.peerID)
	return l.admitting(time.Now()) && l.ctx.Err() == nil && i >= 0 && !l.m.cfg.RemoteOff && !l.m.cfg.Peers[i].NoAccess && slices.ContainsFunc(l.remote, func(s service) bool { return s.ID == id && s.Generation == gen && gen != 0 })
}

// Called only after mutual authentication, with the manager lock held.
func (l *link) demandMessage(v message) error {
	if !validKey(v.ID) {
		return invalidCode
	}
	switch v.Kind {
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
	defer func() {
		m.mu.Lock()
		if n.current() {
			l.pathFailure = "服务通道已断开，下次访问将重新连接"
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
	if n.host {
		m.mu.Lock()
		if !n.current() || !l.admitting(time.Now()) || granted == nil || granted.ctx.Err() != nil || l.grants[granted.svc.ID] != granted {
			m.mu.Unlock()
			return
		}
		l.send(message{Kind: "admit-v1", ID: n.request, Name: n.name, Key: n.key})
		m.mu.Unlock()
	}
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
	begin = time.Now()
	raw, err := pair.Connect(ctx)
	l.perf.connect.record(begin)
	if err != nil {
		return
	}
	defer raw.Close()
	begin = time.Now()
	m.mu.Lock()
	cfg := peerTLS(l.sessionKeys.local, l.sessionKeys.remote)
	m.mu.Unlock()
	cfg.NextProtos = []string{"linkx-service-v5"}
	var secure *tls.Conn
	if n.host {
		secure = tls.Server(raw, cfg)
	} else {
		secure = tls.Client(raw, cfg)
	}
	if secure.HandshakeContext(ctx) != nil || secure.ConnectionState().NegotiatedProtocol != "linkx-service-v5" {
		return
	}
	opts := yamux.DefaultConfig()
	opts.LogOutput = io.Discard
	opts.EnableKeepAlive = false
	opts.AcceptBacklog = deviceFlows
	opts.MaxStreamWindowSize = 1024 * 1024
	opts.ConnectionWriteTimeout = 6 * time.Second
	opts.StreamOpenTimeout = 8 * time.Second
	opts.StreamCloseTimeout = 10 * time.Second
	var mux *yamux.Session
	if n.host {
		mux, err = yamux.Server(secure, opts)
	} else {
		mux, err = yamux.Client(secure, opts)
	}
	if err != nil {
		return
	}
	defer mux.Close()
	elapsed, err := mux.Ping()
	if err != nil || ctx.Err() != nil {
		return
	}
	n.rtt.Store(max(1, elapsed.Milliseconds()))
	l.perf.verify.record(begin)
	cancel()
	release()
	m.mu.Lock()
	if !n.current() {
		m.mu.Unlock()
		return
	}
	n.mux = mux
	n.packets, _ = pair.(easytier.PacketFactory)
	n.idleSince = time.Now()
	l.pathFailure = ""
	close(n.ready)
	m.log(l.name(), "独立服务通道已就绪")
	m.mu.Unlock()
	if n.host {
		go n.accept()
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		n.sample(pair)
		select {
		case <-n.ctx.Done():
			return
		case <-mux.CloseChan():
			return
		case now := <-tick.C:
			m.mu.Lock()
			if n.current() && n.maintainSeed(now, mux.NumStreams()) {
				n.retire(true)
			}
			m.mu.Unlock()
			if n.ctx.Err() != nil {
				return
			}
			if elapsed, e := mux.Ping(); e == nil {
				n.rtt.Store(max(1, elapsed.Milliseconds()))
			} else {
				return
			}
		}
	}
}
func (n *demandNetwork) expired(now time.Time, streams int) bool {
	if streams > 0 || n.refs > 0 {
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
		l.diagnostic.Startup = &startup
	}
	n.trace.Events = events
	if d.Valid() {
		n.trace.record(d, time.Since(n.began))
		l.recordDiagnostic(d)
	}
	if path == n.route() {
		return
	}
	if path != "" {
		if path == "direct" && l.directMS == 0 {
			l.directMS = time.Since(l.started).Milliseconds()
		}
		if n.route() != "" {
			l.perf.switches.Add(1)
		}
		l.m.log(l.name(), map[string]string{"direct": "服务路径 · 直连", "relay": "服务路径 · 云端中继"}[path])
	}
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
func (n *demandNetwork) accept() {
	for {
		c, err := n.mux.Accept()
		if err != nil {
			return
		}
		if !n.l.reserve() {
			c.Close()
			continue
		}
		n.l.m.mu.Lock()
		if !n.current() {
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
			current := n.current()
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
		request, err := randomID()
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		n = l.newDemand(false, request)
		l.send(message{Kind: "wake-v1", ID: request, Key: id, Name: strconv.FormatUint(gen, 10)})
	}
	n.refs++
	m.mu.Unlock()
	success := false
	defer func() {
		if !success {
			m.mu.Lock()
			n.refs--
			if n.refs == 0 && n.mux == nil && n.current() {
				if ctx.Err() == context.DeadlineExceeded {
					l.pathFailure = "建立服务通道超时，请重试"
				}
				n.retire(true)
			}
			m.mu.Unlock()
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-n.ctx.Done():
		return nil, net.ErrClosed
	case <-n.ready:
	}
	m.mu.Lock()
	active := n.current() && l.canUse(id, gen)
	m.mu.Unlock()
	if !active {
		return nil, errors.New("授权已撤销")
	}
	c, err := openMux(ctx, n.mux)
	if err != nil {
		return nil, err
	}
	success = true
	return &demandConn{Conn: c, network: n}, nil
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
// with new outbound reservations. For busy direct networks release only the
// bootstrap socket, after both authenticated endpoints agree on this network.
// The adapter reconnects automatically on path loss or a stale peer report.
func (n *demandNetwork) maintainSeed(now time.Time, streams int) bool {
	if n.expired(now, streams) {
		return true
	}
	pressure := n.pressure.Swap(false)
	if pressure && !n.host && streams == 0 && n.refs == 0 && now.Sub(n.idleSince) >= 3*time.Second {
		return true
	}
	if n.route() != "direct" || n.peerDirect.IsZero() || now.Sub(n.peerDirect) > 12*time.Second {
		n.parked = false
	} else if pressure && !n.parked && !n.directSince.IsZero() && now.Sub(n.directSince) >= 6*time.Second && n.seedCancel != nil {
		n.parked = true
		n.seedCancel()
	}
	return false
}
