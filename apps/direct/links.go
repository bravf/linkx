package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
	"linkx.local/cloud/fabric"
)

const streamPrefix = "linkx/5/service/"

var clientVersion = "0.34.0"
var errControlLost = errors.New("控制通道已断开")

type message struct {
	QUIC         bool         `json:"quic,omitempty"`
	Offer        *socketOffer `json:"offer,omitempty"`
	SharedDirect string       `json:"sharedDirect,omitempty"`
	AccessDirect string       `json:"accessDirect,omitempty"`
	Report       *pathReport  `json:"pathReport,omitempty"`
	Version      string       `json:"version,omitempty"`
	Kind         string       `json:"kind"`
	ID           string       `json:"id,omitempty"`
	Name         string       `json:"name,omitempty"`
	Key          string       `json:"key,omitempty"`
	Services     []service    `json:"services,omitempty"`
	Stamp        int64        `json:"stamp,omitempty"`
}
type grant struct {
	generation uint64
	svc        service
	t          target
	ctx        context.Context
	cancel     context.CancelFunc
}
type link struct {
	synced        bool
	opens, upload *rate.Limiter
	generation    uint64
	usage         sharingUsage

	inbound, outbound *demandNetwork
	frames            chan fabric.Frame
	resume            chan struct{}
	nativeDatagrams   atomic.Uint64
	lastEcho          atomic.Int64

	perf performance

	saved              atomic.Int64
	rates              rateSample
	resync             string
	lastChallenge      int64
	lastAck            int64
	started            time.Time
	onlineMS, directMS int64
	warmTried          bool
	drops              uint32
	lastDrop           string
	remoteReport       *pathReport

	peerVersion, pathFailure string
	sessionKeys              *sessionKeys

	pendingServices []service

	health map[service]checkResult

	m            *manager
	ctx          context.Context
	cancel       context.CancelFunc
	host         bool
	secret       string
	peerID       string
	online       bool
	status, note string
	remote       []service
	grants       map[string]*grant
	queue        chan message
	slots        chan struct{}
	tx, rx       atomic.Int64
	latency      int64
	lastPong     time.Time
}

func validKey(s string) bool {
	b, e := base64.RawURLEncoding.DecodeString(s)
	return e == nil && len(b) == 24 && len(s) == 32
}
func mac(key string, b []byte) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write(b)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:24])
}

func (m *manager) newLink(host bool, key, peer string) *link {
	if m.flows == nil {
		m.flows = make(chan struct{}, machineFlows)
		m.upload = newQueue()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &link{frames: make(chan fabric.Frame, 64), resume: make(chan struct{}, 1), started: time.Now(), m: m, ctx: ctx, cancel: cancel, host: host, secret: key, peerID: peer, status: "connecting", grants: map[string]*grant{}, opens: rate.NewLimiter(120, deviceFlows), upload: rate.NewLimiter(deviceRate, 128<<10), slots: make(chan struct{}, deviceFlows), queue: make(chan message, 32)}
}
func (m *manager) start(p trust) {
	m.ensureBus()
	l := m.newLink(p.Host, p.Secret, p.ID)
	if prev := m.links[p.ID]; prev != nil {
		l.pathFailure = prev.pathFailure
	}
	m.links[p.ID] = l
	go l.run()
}
func (l *link) stop() {
	l.cancel()
	for _, g := range l.grants {
		g.cancel()
	}
	l.online = false
}
func (l *link) run() {
	err := l.connect()
	l.cancel()
	m := l.m
	m.mu.Lock()
	defer m.mu.Unlock()
	wasOnline := l.online
	l.stop()
	if m.stopped {
		return
	}
	note := "连接已断开"
	if err != nil {
		note = err.Error()
	}
	if m.links[l.peerID] != l {
		return
	}
	if wasOnline {
		m.log(l.name(), "连接已断开")
	}
	l.status = "offline"
	m.refreshRoutes()
	l.note = note
	if wasOnline {
		l.pathFailure = note
	}
	// Retry promptly after losing a live connection. Failed attempts
	// retain the normal interval while the peer is offline.
	retry := time.Second
	if wasOnline {
		retry = 300 * time.Millisecond
	}
	time.AfterFunc(jitter(retry), func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		i := m.peer(l.peerID)
		if !m.stopped && m.links[l.peerID] == l && i >= 0 && !m.cfg.Peers[i].Paused {
			m.start(m.cfg.Peers[i])
		}
	})
}

func (l *link) name() string {
	if i := l.m.peer(l.peerID); i >= 0 {
		return l.m.cfg.Peers[i].Name
	}
	return "未知设备"
}
func (l *link) send(v message) {
	select {
	case l.queue <- v:
	default:
		l.cancel()
	}
}
func (l *link) control(c channel) error {
	m := l.m
	m.mu.Lock()
	hello := message{Version: clientVersion, Kind: "hello", ID: m.cfg.Self.ID, Name: m.cfg.Self.Name}
	l.lastPong = time.Now()
	l.send(hello)
	m.mu.Unlock()
	return l.controlLoop(c)
}

// Stop and join both workers before changing the control transport. A
// partial services-part batch must never cross the transport boundary.
func (l *link) controlLoop(c channel) error {
	first := true
	m := l.m
	ctx, cancel := context.WithCancel(l.ctx)
	var workers sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer func() { cancel(); stop(); c.Close(); workers.Wait() }()
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case v := <-l.queue:
				b, e := json.Marshal(v)
				if e != nil || len(b) > 16384 {
					l.cancel()
					return
				}
				c.SetWriteDeadline(time.Now().Add(6 * time.Second))
				if _, e = c.Write(b); e != nil {
					c.Close()
					return
				}
			}
		}
	})
	workers.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		lease := time.NewTimer(controlLease)
		defer lease.Stop()
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-lease.C:
				m.mu.Lock()
				remaining := controlLease - l.controlAge(time.Now())
				m.mu.Unlock()
				if remaining <= 0 {
					l.cancel()
					return
				}
				lease.Reset(remaining)
			case <-tick.C:
				m.mu.Lock()
				if !l.controlTick(time.Now()) {
					m.mu.Unlock()
					l.cancel()
					return
				}
				l.renewPathCertificate(time.Now())
				if m.bus == nil || m.bus.connected.Load() {
					l.probeControl()
				}
				m.mu.Unlock()
			}
		}
	})
	buf := make([]byte, 16384)

	for {
		select {
		case <-ctx.Done():
			return errors.New("连接已结束，请检查网络或重新添加")
		default:
		}
		c.SetReadDeadline(time.Now().Add(controlLease + 5*time.Second))
		n, e := c.Read(buf)
		if e != nil {
			return errControlLost
		}
		var msg message
		if json.Unmarshal(buf[:n], &msg) != nil {
			return invalidCode
		}
		m.mu.Lock()
		if l.ctx.Err() != nil || m.stopped {
			m.mu.Unlock()
			return context.Canceled
		}
		e = l.receive(msg, first)
		m.mu.Unlock()
		if e != nil {
			return e
		}
		first = false
	}
}
func (l *link) receive(v message, first bool) error {
	m := l.m
	if first {
		if v.Kind != "hello" || !validKey(v.ID) || !validName(v.Name) {
			return errors.New("设备信息无效，请确认两端版本一致")
		}
		if validName(v.Version) && len(v.Version) <= 32 && strings.Trim(v.Version, "0123456789.") == "" {
			l.peerVersion = v.Version
		}

		if v.ID == m.cfg.Self.ID {
			return errors.New("不能添加本机")
		}
		if l.peerID != v.ID || m.links[v.ID] != l || !validKey(l.secret) {
			return invalidCode
		}
		if l.sessionKeys == nil {
			return invalidCode
		}
		l.activate()
		return nil
	}
	switch v.Kind {
	case "host-socket-v1", "visitor-socket-v1", "wake-v1", "admit-v1", "withdraw-v1", "leave-v1":
		return l.demandMessage(v)
	case "et-cert-v1":
		return l.acceptPathCertificate(v.Key, time.Now())
	case "ping":
		l.inbound.observePeer(v.AccessDirect, time.Now())
		l.outbound.observePeer(v.SharedDirect, time.Now())
		{
			l.remoteReport = nil
			if v.Report != nil && v.Report.valid() {
				d := *v.Report
				l.remoteReport = &d

			}
		}
		if v.ID != "" {
			if !validKey(v.ID) {
				return invalidCode
			}
			// The pong is serialized AFTER the complete current snapshot.
			l.publishSnapshot(m.snapshot(), true, v.ID)
		}
		l.send(message{Kind: "pong", ID: v.ID, Stamp: v.Stamp})
	case "pong":
		l.ackControl(v, time.Now())
	case "services-part", "services":
		if !l.online || len(l.pendingServices)+len(v.Services) > maxRules {
			return invalidCode
		}
		if v.Kind == "services-part" {
			if len(v.Services) == 0 {
				return invalidCode
			}
			l.pendingServices = append(l.pendingServices, v.Services...)
			return nil
		}
		v.Services = append(l.pendingServices, v.Services...)
		l.pendingServices = nil
		if len(v.Services) > maxRules {
			return invalidCode
		}
		seen := map[string]bool{}
		for _, s := range v.Services {
			valid := (s.Protocol == "" || (s.Protocol == "udp" || s.Protocol == "ping")) && s.valid()
			if s.Group != "" && !validKey(s.Group) {
				return invalidCode
			}
			if s.Site && (!s.Dynamic || s.Protocol != "" || (s.Port != 80 && s.Port != 443)) {
				return invalidCode
			}
			if s.Generation == 0 || !valid || !validKey(s.ID) || !validName(s.Name) || seen[s.ID] {
				return invalidCode
			}
			seen[s.ID] = true
		}
		l.remote = v.Services
		if l.resync != "" && v.ID == l.resync {
			l.synced = true
		}
		if len(l.remote) == 0 {
			l.outbound.retire(true)
		}
		m.refreshRoutes()
	default:
		return invalidCode
	}
	return nil
}
func (l *link) activate() {
	m := l.m
	l.status = "online"
	l.pathFailure = ""
	l.note = ""
	l.online = true
	if !l.started.IsZero() {
		l.onlineMS = time.Since(l.started).Milliseconds()

	}
	if l.peerVersion != "" {
		m.log(l.name(), "对端版本 · LinkX "+l.peerVersion)
	}
	m.log(l.name(), "已建立加密同步连接，等待访问")
	l.syncGrants(m.snapshot())
}
func (l *link) syncGrants(snap grantSnapshot) { l.publishSnapshot(snap, false, "") }

func (l *link) publishSnapshot(snap grantSnapshot, force bool, id string) {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	var services []service
	next := map[string]*grant{}
	changed := false
	for _, r := range l.m.cfg.Rules {
		if !r.Enabled || !slices.Contains(r.Peers, l.peerID) {
			continue
		}
		t, ok := l.m.target(r, snap)
		if !ok {
			continue
		}
		for _, part := range r.parts() {

			g := l.grants[part.ID]
			if g == nil || g.svc != part || g.t != t {
				ctx, cancel := context.WithCancel(l.ctx)
				l.generation++
				g = &grant{svc: part, t: t, ctx: ctx, cancel: cancel, generation: l.generation}
				changed = true
			}
			next[part.ID] = g
			svc := part
			svc.Generation = g.generation
			svc.Group, svc.Site = r.ID, r.Website != nil
			services = append(services, svc)
		}
	}
	for k, g := range l.grants {
		if g != next[k] {
			g.cancel()
			changed = true
		}
	}
	l.grants = next
	if len(next) == 0 {
		l.inbound.retire(true)
	}
	if i := l.m.peer(l.peerID); i < 0 || l.m.cfg.Peers[i].NoAccess {
		l.outbound.retire(true)
	}
	if changed || force {
		// Give the receiver a single atomic snapshot even with long DNS names.
		{
			for len(services) > 16 {
				l.send(message{Kind: "services-part", Services: services[:16]})
				services = services[16:]
			}
		}
		l.send(message{Kind: "services", Services: services, ID: id})
	}
}
func (l *link) serve(id, request string, c channel) {
	defer c.Close()
	l.m.mu.Lock()
	g := l.grants[id]
	active := l.admitting(time.Now())
	{
		f, ok := c.(framed)
		d, okConn := f.Conn.(*demandConn)
		active = active && ok && okConn && d.network != nil && d.network == l.inbound && d.network.current() && g != nil && d.generation == g.generation
	}
	l.m.mu.Unlock()
	if !active || g == nil || g.ctx.Err() != nil {
		l.perf.denied.Add(1)
		return
	}
	lookup := time.Now()
	t, e := g.resolve(request, l.m.loopback)
	l.perf.resolve.record(lookup)
	if e != nil || g.ctx.Err() != nil {
		l.perf.denied.Add(1)
		if e != nil && g.ctx.Err() == nil && g.t.stamp == websiteGrant {
			l.event("网站未接通 · " + g.svc.Name + " · " + e.Error())
		}
		c.Write([]byte{0})
		return
	}
	if g.svc.Protocol != "" {
		l.servePacket(g, t, c)
		return
	}
	name := g.svc.Name
	if request != "" {
		name += " · " + request
	}
	if g.t.stamp == websiteGrant {
		name += " · " + t.proxy.label()
	}
	dialStart := time.Now()
	conn, e := t.dial(g.ctx)
	l.perf.dial.record(dialStart)
	if e != nil {
		l.perf.targetErrors.Add(1)
		c.Write([]byte{0})
		if errors.Is(e, errProxy) {
			l.event("系统代理未接通 · " + name)
		} else {
			l.event("目标连接失败 · " + name)
		}
		return
	}
	defer conn.Close()
	if g.ctx.Err() != nil {
		return
	}
	if _, e = c.Write([]byte{1}); e != nil {
		return
	}
	defer track(c)()
	l.event("对方访问 · " + name)
	c = l.perf.wrap(c, time.Time{})
	{
		c = &assetSender{channel: c, saved: &l.saved}
	}
	defer l.usage.start()()
	bridge(g.ctx, c, &usageConn{conn, &l.usage, g.ctx, l}, &l.tx, &l.rx)
}
func (l *link) event(event string) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if l.ctx.Err() == nil {
		l.m.log(l.name(), event)
	}
}
func (l *link) dial(ctx context.Context, s service, a netip.AddrPort, conn net.Conn) {
	if conn != nil {
		defer conn.Close()
	}
	defer l.releaseFlow()
	began := time.Now()
	reported := false
	failure := &l.perf.openFailures
	defer func() {
		if !reported {
			if ctx.Err() == nil {
				failure.Add(1)
				l.perf.failures.Add(1)
			}
			l.report(ctx, s, "interrupted")
		}
	}()
	if ctx.Err() != nil {
		return
	}
	label := streamPrefix + s.ID
	if s.Dynamic {
		label += "/" + s.Domain
	} else if s.Port == 0 {
		label += "/" + a.String()
		s.Name += " · " + a.String()
	}
	var c channel
	{
		stream, err := l.openDemand(ctx, s.ID, s.Generation)
		label = strconv.FormatUint(s.Generation, 10) + "/" + label
		l.perf.open.record(began)
		if err != nil {
			return
		}
		failure = &l.perf.labelFailures
		f := framed{stream}
		if ctx.Err() != nil {
			f.Close()
			return
		}
		unhook := context.AfterFunc(ctx, func() { f.Close() })
		defer unhook()
		f.SetWriteDeadline(time.Now().Add(6 * time.Second))
		if _, err = f.Write([]byte(label)); err != nil {
			f.Close()
			return
		}
		f.SetWriteDeadline(time.Time{})
		c = f
	}
	if c == nil {
		return
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() {
		if conn != nil {
			conn.Close()
		}
		c.Close()
	})
	defer stop()
	if s.Protocol != "" {
		if conn != nil {
			reported = true
			l.accessPacket(ctx, conn, c, s)
		}
		return
	}
	failure = &l.perf.responseFailures
	ready := func() bool {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		var b [8]byte
		n, e := c.Read(b[:])
		if e != nil || n != 1 || b[0] != 1 {
			if e == nil && n == 1 && b[0] == 0 {
				l.perf.unreachable.Add(1)
				l.perf.failures.Add(1)
				l.report(ctx, s, "unreachable")
				reported = true
			}
			if ctx.Err() == nil {
				if reported {
					l.event("共享端未接通目标 · " + s.Name)
				} else {
					l.event("等待共享端应答中断 · " + s.Name)
				}
			}
			return false
		}
		c.SetReadDeadline(time.Time{})
		l.report(ctx, s, "reachable")
		reported = true
		if conn != nil {
			l.m.mu.Lock()
			if l.ctx.Err() == nil {
				l.m.appendRecord(record{At: time.Now().Unix(), Device: l.name(), Event: "本机访问 · " + s.Name, Recent: recentTag(l.peerID, s.ID)})
			}
			l.m.mu.Unlock()
		}
		return true
	}
	if conn == nil {
		ready()
		return
	}
	defer track(c)()
	var data channel = l.perf.wrap(c, began)
	{
		data = assetReceiver{channel: data, saved: &l.saved}
	}
	bridgeReady(ctx, data, conn, &l.tx, &l.rx, ready)
}
