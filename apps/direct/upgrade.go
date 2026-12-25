package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"linkx.local/direct/internal/easytier"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
)

// A new encrypted control session always creates a new private pair-scoped
// network. Neither the pairing secret nor the relay ticket goes to EasyTier.
type upgrade struct {
	incoming     chan net.Conn
	engine       easytier.Factory
	name, secret string
	local        tls.Certificate
	remote       *x509.Certificate
}
type pathProbe struct {
	done chan struct{}
	ok   bool
}

type directPath struct {
	since    time.Time
	draining atomic.Bool
	lastData atomic.Int64
	hot      bool
	meter    loadMeter
	pool     *lanePool
	opening  int // guarded by lanePool.mu
	probeMu  sync.Mutex
	flight   *pathProbe
	control  net.Conn
	suspect  atomic.Bool
	mux      *yamux.Session
	latency  atomic.Int64
}

func newUpgrade(engine easytier.Factory, state tls.ConnectionState, local tls.Certificate, remote *x509.Certificate) *upgrade {
	if engine == nil {
		return nil
	}
	export, err := state.ExportKeyingMaterial("EXPORTER-LinkX-EasyTier-v1", nil, 48)
	if err != nil {
		return nil
	}
	return &upgrade{incoming: make(chan net.Conn, 1), engine: engine, name: base64.RawURLEncoding.EncodeToString(export[:24]), secret: base64.RawURLEncoding.EncodeToString(export[24:]), local: local, remote: remote}
}

func (l *link) pathStatus(state, failure string) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if l.ctx.Err() != nil {
		return
	}
	l.engineState = state
	if failure != "" {
		l.pathFailure = failure
		if state == "等待重试" {
			l.diagnostic.Stage = "retry"
		}
	}
}

func (l *link) maintainPath(u *upgrade) {
	for backoff := time.Second; l.ctx.Err() == nil; backoff = min(30*time.Second, backoff*2) {
		l.pathStage("starting", "正在准备直连")
		ctx, cancel := context.WithTimeout(l.ctx, 12*time.Second)
		start := time.Now()
		pair, err := u.engine.Start(ctx, l.host, u.name, u.secret, l.rendezvousStream)
		l.perf.engine.record(start)
		cancel()
		if err == nil {
			before := l.perf.switches.Load()
			l.runPath(pair, u)
			if l.perf.switches.Load() != before {
				backoff = time.Second
			}
		} else if err == easytier.ErrLocalJoin {
			l.pathStatus("等待重试", easytier.ConnectFailure(err))
			l.logRecovery(err)
		} else {
			l.pathStatus("等待重试", "直连组件启动失败或超时")
		}
		if l.waitPath(backoff) != nil {
			return
		}
	}
}
func (l *link) runPath(pair easytier.Pair, u *upgrade) {
	// Closing the instance wakes a native accept/dial even during teardown.
	if f, ok := pair.(easytier.PacketFactory); ok && l.packets {
		v := &packetPair{f}
		l.packetPair.Store(v)
		defer l.packetPair.CompareAndSwap(v, nil)
	}
	stopSampling := l.observePair(pair)
	defer stopSampling()
	var pool *lanePool
	if lanes, ok := pair.(easytier.LaneConnector); ok && l.parallel {
		pool = &lanePool{connector: lanes}
	}
	life, cancel := context.WithCancel(l.ctx)
	closePair := sync.OnceFunc(pair.Close)
	stop := context.AfterFunc(l.ctx, closePair)
	defer func() {
		cancel()
		stop()
		closePair()
		if pool != nil {
			pool.workers.Wait()
		}
	}()
	for l.ctx.Err() == nil {
		l.pathStage("stream", "正在尝试直连")
		start := time.Now()
		raw, err := pair.Connect(l.ctx)
		l.perf.connect.record(start)
		if err != nil {
			l.pathStatus("等待重试", easytier.ConnectFailure(err))
			if err == easytier.ErrCoordination {
				l.logRecovery(err)
			}
			return
		}
		// Read just the numeric milestones before authentication. The periodic
		// sampler can miss a fast connection. Never hold the manager lock across FFI.
		if sr, ok := pair.(easytier.StartupReporter); ok {
			if s := sr.Startup(); s.Valid() && s != (easytier.Startup{}) {
				l.m.mu.Lock()
				l.diagnostic.Startup = &s
				l.m.mu.Unlock()
			}
		}
		l.authenticatePath(raw, u, pool, life)
		if l.waitPath(450*time.Millisecond) != nil {
			return
		}
	}
}
func (l *link) authenticatePath(raw net.Conn, u *upgrade, pool *lanePool, life context.Context) {
	start := time.Now()
	l.pathStage("identity", "正在校验直连身份")
	defer raw.Close()
	stop := context.AfterFunc(l.ctx, func() { raw.Close() })
	defer stop()
	l.m.mu.Lock()
	cfg := peerTLS(u.local, u.remote)
	l.m.mu.Unlock()
	cfg.NextProtos = []string{"linkx-service-v1"}
	var secure *tls.Conn
	if l.host {
		secure = tls.Server(raw, cfg)
	} else {
		secure = tls.Client(raw, cfg)
	}
	ctx, cancel := context.WithTimeout(l.ctx, 6*time.Second)
	err := secure.HandshakeContext(ctx)
	cancel()
	if err != nil || secure.ConnectionState().NegotiatedProtocol != "linkx-service-v1" {
		l.pathStatus("等待重试", "直连身份校验未完成")
		return
	}
	opts := yamux.DefaultConfig()
	opts.EnableKeepAlive = false
	opts.MaxStreamWindowSize = 1024 * 1024
	opts.LogOutput = io.Discard
	opts.ConnectionWriteTimeout = 4 * time.Second
	opts.StreamOpenTimeout = 6 * time.Second
	opts.StreamCloseTimeout = 10 * time.Second
	opts.AcceptBacklog = 96
	var session *yamux.Session
	if l.host {
		session, err = yamux.Server(secure, opts)
	} else {
		session, err = yamux.Client(secure, opts)
	}
	if err != nil {
		l.pathStatus("等待重试", "直连会话初始化失败")
		return
	}
	defer session.Close()
	l.pathStage("ping", "正在验证直连往返")
	d := &directPath{mux: session, pool: pool}
	// A successful Ping confirms both endpoints accepted the pinned certificate.
	ping := func() bool {
		elapsed, e := session.Ping()
		if e != nil {
			return false
		}
		d.latency.Store(max(1, elapsed.Milliseconds()))
		if d.suspect.Swap(false) {
			l.m.mu.Lock()
			if l.preferred.Load() == d {
				l.pathFailure = ""
				l.engineState = "已直连"
			}
			l.m.mu.Unlock()
		}
		return true
	}
	if !l.standby && !ping() {
		l.pathStatus("等待重试", "直连往返验证失败")
		return
	}
	if l.standby {
		l.pathStage("standby", "正在建立备用控制通道")
		// The first stream is reserved before either endpoint publishes the path.
		ctx, cancel := context.WithTimeout(l.ctx, 6*time.Second)
		if l.host {
			d.control, err = session.AcceptStreamWithContext(ctx)
		} else {
			d.control, err = session.Open()
		}
		cancel()
		if err != nil {
			l.pathStatus("等待重试", "直连备用通道未建立")
			return
		}
		defer d.control.Close()
		if !ping() {
			l.pathStatus("等待重试", "直连备用通道未响应")
			return
		}
	}
	m := l.m
	m.mu.Lock()
	if !l.online || m.links[l.peerID] != l || l.ctx.Err() != nil || m.stopped {
		m.mu.Unlock()
		return
	}
	l.engineState = "已直连"
	l.diagnostic.Stage = "direct"
	l.diagnostic.Code = 0
	l.pathFailure = ""
	l.diagnosticLogged = false
	if l.directMS == 0 && !l.started.IsZero() {
		l.directMS = time.Since(l.started).Milliseconds()
	}
	l.perf.verify.record(start)
	l.perf.switches.Add(1)
	d.since = time.Now()
	l.preferred.Store(d)
	if l.perf.switches.Load() == 1 && l.onlineMS > 0 && l.directMS >= l.onlineMS {
		m.log(l.name(), fmt.Sprintf("首次可用 %d ms · 可用到直连 %d ms · 等待对端 %d ms · 收集地址 %d ms · 首轮直连 %d ms", l.onlineMS, l.directMS-l.onlineMS, l.perf.peerWait.mean(), l.perf.gather.mean(), l.perf.ice.mean()))
	}
	m.log(l.name(), fmt.Sprintf("新连接已切换到直连 · 准备 %d ms · 建立通道 %d ms · 验证 %d ms", l.perf.engine.mean(), l.perf.connect.mean(), l.perf.verify.mean()))
	if s := l.diagnostic.Startup; s != nil && s.Summary() != "" {
		m.log(l.name(), s.Summary())
	}
	m.mu.Unlock()
	defer func() {
		if l.preferred.CompareAndSwap(d, nil) && l.ctx.Err() == nil {
			if l.mux != nil && l.mux.IsClosed() {
				l.cancel()
				return
			}
			m.mu.Lock()
			l.perf.switches.Add(1)
			l.pathSince = time.Now()
			m.mu.Unlock()
			l.pathStatus("等待重试", "直连已中断")
			l.event("直连已断开，新连接恢复使用加密中继")
		}
	}()
	go l.acceptOn(session, d, false)
	if pool != nil {
		pool.start(life, l, u)
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-session.CloseChan():
			return
		case <-tick.C:
			if !ping() {
				return
			}
		}
	}
}

// Share only an in-flight probe on this authenticated path. Never reuse
// a completed result for a later request: a silent outage must still be
// detected before sending its service label.
func (d *directPath) pendingProbe() *pathProbe {
	d.probeMu.Lock()
	defer d.probeMu.Unlock()
	if d.flight != nil {
		return d.flight
	}
	p := &pathProbe{done: make(chan struct{})}
	d.flight = p
	go func() {
		rtt, err := d.mux.Ping()
		if err == nil {
			d.latency.Store(max(1, rtt.Milliseconds()))
		}
		d.probeMu.Lock()
		d.flight = nil
		p.ok = err == nil
		close(p.done)
		d.probeMu.Unlock()
	}()
	return p
}

func (d *directPath) probe(ctx context.Context) bool {
	if d.draining.Load() || d.suspect.Load() || d.mux.IsClosed() {
		return false
	}
	// Only a busy data lane with recent inbound payload can skip waiting.
	// Cold paths and the primary always prove liveness before a label.
	if d.hot && d.mux.NumStreams() > 0 {
		age := time.Now().UnixMilli() - d.lastData.Load()
		if age >= 0 && age < max(25, min(200, d.latency.Load()*2)) {
			return true
		}
	}
	p := d.pendingProbe()
	timer := time.NewTimer(time.Duration(min(1500, max(400, d.latency.Load()*5))) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.ok && !d.mux.IsClosed() && !d.suspect.Load()
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

const rendezvousLabel = "linkx/3/easytier-control-v1"

// The initial LinkX TLS session authenticates the one internal rendezvous
// channel. It cannot request a destination and is never opened on a service path.
func (l *link) rendezvousStream(ctx context.Context) (net.Conn, error) {
	if l.host {
		select {
		case c := <-l.upgrade.incoming:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.ctx.Done():
			return nil, net.ErrClosed
		}
	}
	c, err := l.mux.Open()
	if err != nil {
		return nil, err
	}
	c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if _, err = (framed{c}).Write([]byte(rendezvousLabel)); err != nil {
		c.Close()
		return nil, err
	}
	c.SetWriteDeadline(time.Time{})
	return c, nil
}
func (l *link) admitRendezvous(session *yamux.Session, c net.Conn) bool {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if !l.host || !l.online || l.ctx.Err() != nil || l.m.stopped || l.m.links[l.peerID] != l || l.upgrade == nil || session != l.mux {
		return false
	}
	select {
	case l.upgrade.incoming <- c:
		return true
	default:
		return false
	}
}

// Refresh only the direct-path certificate, via the already authenticated
// control channel. The public key remains pinned for the entire pairing session.
// Callers hold the manager lock. A live service connection is left untouched.
func (l *link) renewPathCertificate(now time.Time) {
	u := l.upgrade
	if !l.online || u == nil || u.local.Leaf == nil || now.Add(10*time.Minute).Before(u.local.Leaf.NotAfter) {
		return
	}
	key, ok := u.local.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		return
	}
	fresh, err := issuePeerCertificate(key, now)
	if err != nil {
		return
	}
	u.local = fresh
	l.send(message{Kind: "et-cert-v1", Key: base64.RawURLEncoding.EncodeToString(fresh.Certificate[0])})
}
func (l *link) acceptPathCertificate(raw string, now time.Time) error {
	u := l.upgrade
	if !l.online || u == nil || u.remote == nil {
		return invalidCode
	}
	cert := parsePeerCertificate(raw)
	if cert == nil || !bytes.Equal(cert.RawSubjectPublicKeyInfo, u.remote.RawSubjectPublicKeyInfo) ||
		!cert.NotAfter.After(u.remote.NotAfter) || cert.NotAfter.After(now.Add(70*time.Minute)) ||
		now.Before(cert.NotBefore) || now.After(cert.NotAfter) || cert.VerifyHostname(relayName) != nil ||
		cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		return invalidCode
	}
	u.remote = cert
	return nil
}
