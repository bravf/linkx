package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/pion/webrtc/v4"
)

const controlLabel = "linkx/3/control"
const streamPrefix = "linkx/3/service/"

var clientVersion = "0.27.1"
var errControlLost = errors.New("控制通道已断开")

type message struct {
	Packets   bool        `json:"packetsV1,omitempty"`
	Adaptive  bool        `json:"adaptiveV1,omitempty"`
	Assets    bool        `json:"staticAssetsV1,omitempty"`
	Parallel  bool        `json:"parallelV1,omitempty"`
	Diagnose  bool        `json:"pathReportV1,omitempty"`
	Report    *pathReport `json:"pathReport,omitempty"`
	Version   string      `json:"version,omitempty"`
	Standby   bool        `json:"standbyV1,omitempty"`
	EasyTier  bool        `json:"easyTierV1,omitempty"`
	Domains   bool        `json:"domains,omitempty"`
	Endpoints bool        `json:"endpoints,omitempty"`
	Scopes    bool        `json:"scopes,omitempty"`
	Kind      string      `json:"kind"`
	ID        string      `json:"id,omitempty"`
	Name      string      `json:"name,omitempty"`
	Key       string      `json:"key,omitempty"`
	Services  []service   `json:"services,omitempty"`
	Stamp     int64       `json:"stamp,omitempty"`
}
type grant struct {
	svc    service
	t      target
	ctx    context.Context
	cancel context.CancelFunc
}
type link struct {
	nativeDatagrams                           atomic.Uint64
	packetPair                                atomic.Pointer[packetPair]
	lastEcho                                  atomic.Int64
	packets                                   bool
	laneWake                                  chan struct{}
	adaptive                                  bool
	burstUntil                                atomic.Int64
	reportAt                                  time.Time
	wakePath                                  chan struct{}
	perf                                      performance
	assets                                    bool
	saved                                     atomic.Int64
	rates                                     rateSample
	startData                                 func()
	extraTickets                              [2]string
	traffic                                   traffic
	relayPool                                 atomic.Pointer[lanePool]
	started                                   time.Time
	onlineMS, directMS                        int64
	parallel                                  bool
	diagnostic                                pathReport
	remoteReport                              *pathReport
	shareDiagnostic, diagnosticLogged         bool
	pathSince, lastRecoveryLog, lastReportLog time.Time
	lastReportKey                             string
	peerVersion, engineState, pathFailure     string
	standby                                   bool
	directControl                             bool

	upgrade            *upgrade
	preferred          atomic.Pointer[directPath]
	domains            bool
	pendingServices    []service
	endpoints          bool
	health             map[service]checkResult
	scopes             bool
	m                  *manager
	ctx                context.Context
	cancel             context.CancelFunc
	host               bool
	rendezvous, secret string
	relayed            bool
	pc                 *webrtc.PeerConnection
	mux                *yamux.Session

	peerID         string
	online         bool
	status, note   string
	remote         []service
	grants         map[string]*grant
	queue          chan message
	slots          chan struct{}
	tx, rx         atomic.Int64
	latency        int64
	lastPong       time.Time
	wakeGeneration uint64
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

// Bind each returning peer's DTLS fingerprint to the locally stored trust.
// Answers also authenticate the exact offer to prevent cross-session reuse.
func auth(key string, v signal, parent string) string {
	if key == "" {
		return ""
	}
	v.Tag = ""
	b, _ := json.Marshal([]any{"linkx3", parent, v})
	return mac(key, b)
}
func (m *manager) newLink(host bool, id, key, peer string) *link {
	ctx, cancel := context.WithCancel(context.Background())
	return &link{laneWake: make(chan struct{}), wakePath: make(chan struct{}, 1), started: time.Now(), m: m, ctx: ctx, cancel: cancel, host: host, rendezvous: id, secret: key, peerID: peer, status: "connecting", grants: map[string]*grant{}, slots: make(chan struct{}, 96), queue: make(chan message, 32)}
}
func (m *manager) start(p trust) {
	l := m.newLink(p.Host, mac(p.Secret, []byte("linkx3/discovery")), p.Secret, p.ID)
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
	if l.pc != nil {
		_ = l.pc.Close()
	}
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
	retry := retryDelay(wasOnline, err, time.Since(l.started))
	time.AfterFunc(jitter(retry), func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		i := m.peer(l.peerID)
		if !m.stopped && m.links[l.peerID] == l && i >= 0 && !m.cfg.Peers[i].Paused {
			m.start(m.cfg.Peers[i])
		}
	})
}

// An empty long poll has already throttled this peer. Keep backoff for
// fast 404s and failures so a failing server cannot trigger a busy loop.
func retryDelay(online bool, err error, elapsed time.Duration) time.Duration {
	if online {
		return 300 * time.Millisecond
	}
	if errors.Is(err, errOfferPending) && elapsed >= 2500*time.Millisecond {
		return 50 * time.Millisecond
	}
	return time.Second
}

func (l *link) name() string {
	if i := l.m.peer(l.peerID); i >= 0 {
		return l.m.cfg.Peers[i].Name
	}
	return "未知设备"
}
func (l *link) wait(d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-l.ctx.Done():
		return context.Canceled
	}
}

// A client without a usable relay must give ICE the full opportunity.
// With a relay, the second direct transport can start as soon as it connects.
func iceWindow(host, canRelay bool) time.Duration {
	if !canRelay {
		return 35 * time.Second
	}
	if host {
		return 500 * time.Millisecond
	}
	return 800 * time.Millisecond
}

func (l *link) connect() error {
	var offer, answer signal
	var err error
	m := l.m
	ctx := context.WithValue(l.ctx, waitForSignal{}, true)
	id := l.rendezvous
	key := l.secret
	outside := !m.loopback
	if !l.host {
		before := time.Now()
		code, e := fetchDiscoveryOffer(ctx, id)
		l.perf.peerWait.record(before)
		if errors.Is(e, errOfferPending) {
			return e
		}
		if e != nil {
			return errors.New("等待对方上线，自动重试中")
		}
		offer, err = decode(code, webrtc.SDPTypeOffer)
		if err != nil || offer.ID != id || offer.Remote != outside || !hmac.Equal([]byte(offer.Tag), []byte(auth(key, offer, ""))) {
			return invalidCode
		}
	}
	var local tls.Certificate
	var ticket string
	pc, e := directPC(outside, m.loopback, m.blockRemoteICE)
	if e != nil {
		return e
	}
	l.pc = pc
	// A closed ICE attempt must not cancel the replacement relay.
	var committed atomic.Bool
	failed := make(chan struct{}, 1)
	failICE := func() {
		select {
		case failed <- struct{}{}:
		default:
		}
		if committed.Load() {
			l.cancel()
		}
	}
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			failICE()
		}
		if s == webrtc.PeerConnectionStateDisconnected {
			time.AfterFunc(12*time.Second, func() {
				if pc.ConnectionState() == webrtc.PeerConnectionStateDisconnected {
					failICE()
				}
			})
		}
	})
	opened := make(chan channel, 1)
	control := func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			c, e := dc.DetachWithDeadline()
			if e != nil {
				failICE()
				return
			}
			select {
			case opened <- c:
			default:
				c.Close()
			}
		})
	}
	var received atomic.Bool
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if !l.host && dc.Label() == controlLabel && received.CompareAndSwap(false, true) {
			control(dc)
			return
		}
		svc, request, ok := parseStream(dc.Label())
		if !ok {
			dc.OnOpen(func() { dc.Close() })
			return
		}
		dc.OnOpen(func() {
			c, e := dc.DetachWithDeadline()
			if e == nil && committed.Load() {
				go l.serve(svc, request, c)
			} else {
				dc.Close()
			}
		})
	})
	if l.host {
		dc, e := pc.CreateDataChannel(controlLabel, nil)
		if e != nil {
			return e
		}
		control(dc)
		// A new offer must never race the deletion of a stale one. Overlap
		// cleanup with candidate collection, then join even on cancellation.
		cleared := make(chan struct{})
		go func() {
			defer close(cleared)
			_ = discoveryRequest(ctx, "DELETE", "/pairs/"+id, nil, nil)
		}()
		defer func() { <-cleared }()
		desc, e := pc.CreateOffer(nil)
		if e != nil {
			return e
		}
		beforeGather := time.Now()
		desc, e = gatherDirect(ctx, pc, desc)
		l.perf.gather.record(beforeGather)
		if e != nil {
			return e
		}
		local, e = advertiseRelay(&desc)
		if e != nil {
			return e
		}

		if m.engine != nil {
			advertiseFastStart(&desc)
		}
		offer = signal{ID: id, Expires: time.Now().Add(pairingTime).Unix(), Remote: outside, Description: desc}
		offer.Tag = auth(key, offer, "")
		code, e := encode(offer)
		if e != nil {
			return e
		}
		<-cleared
		if e = signalRequest(ctx, "POST", "/pairs/"+id, map[string]string{"code": code}, nil, &ticket); e != nil {
			return e
		}
		m.mu.Lock()
		l.status = "offline"
		l.note = "等待对方上线"
		m.mu.Unlock()
		before := time.Now()
		answer, err = l.waitAnswer(offer)
		l.perf.peerWait.record(before)
		// Cleanup and ICE negotiation are independent. Join cleanup before a
		// new offer can reuse this pair's stable discovery identifier.
		cleaned := make(chan struct{})
		go func() { defer close(cleaned); deleteDiscoveryPair(id) }()
		defer func() { <-cleaned }()
		if err != nil {
			return err
		}
		if err = pc.SetRemoteDescription(answer.Description); err != nil {
			return invalidCode
		}
	} else {
		if e = pc.SetRemoteDescription(offer.Description); e != nil {
			return invalidCode
		}
		desc, e := pc.CreateAnswer(nil)
		if e != nil {
			return e
		}
		beforeGather := time.Now()
		desc, e = gatherDirect(ctx, pc, desc)
		l.perf.gather.record(beforeGather)
		if e != nil {
			return e
		}
		if relayCert(offer.Description.SDP) != nil {
			local, e = advertiseRelay(&desc)
			if e != nil {
				return e
			}
		}

		if m.engine != nil && supportsFastStart(offer.Description.SDP) {
			advertiseFastStart(&desc)
		}
		answer = signal{ID: id, Expires: offer.Expires, Remote: outside, Description: desc}
		answer.Tag = auth(key, answer, offer.Tag)
		code, e := encode(answer)
		if e != nil {
			return e
		}
		if e = signalRequest(ctx, "PUT", "/pairs/"+id+"/answer", map[string]string{"code": code}, nil, &ticket); e != nil {
			return e
		}
	}
	m.mu.Lock()
	localSDP := answer.Description.SDP
	if l.host {
		localSDP = offer.Description.SDP
	}
	l.diagnostic = candidateReport(localSDP)
	l.status = "connecting"
	l.note = ""
	m.mu.Unlock()
	other := offer
	if l.host {
		other = answer
	}
	remote := relayCert(other.Description.SDP)
	canRelay := remote != nil && len(local.Certificate) > 0 && ticket != ""
	if !l.started.IsZero() {
		l.perf.signaling.record(l.started)
	}
	iceStart := time.Now()
	wait := iceWindow(l.host, canRelay)
	tickets := strings.Split(ticket, ",")
	var prepared <-chan relaySocket
	var relayReady <-chan struct{}
	var abandon context.CancelFunc
	if canRelay {
		prepared, relayReady, abandon = prepareRelay(ctx, tickets[0])
		defer abandon()
	}

	fast := canRelay && supportsFastStart(localSDP) && supportsFastStart(other.Description.SDP)
	c, err := awaitInitialPath(ctx, opened, failed, relayReady, wait, l.host, fast, pc.ICEConnectionState)
	l.perf.ice.record(iceStart)
	if err != nil {
		return err
	}
	if c != nil {
		if abandon != nil {
			abandon()
		}
		committed.Store(true)
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		return l.control(c)
	}
	if !canRelay {
		return errors.New("直连未建立，请确认两端和发现服务都支持中继")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = pc.Close()
	l.pathStatus("正在连接中继", "首次直连未建立，已尝试加密中继")

	if len(tickets) == 3 && tickets[1] != "" && tickets[2] != "" {
		l.extraTickets = [2]string{tickets[1], tickets[2]}
	}
	return l.useRelay(local, remote, prepared)
}
func (l *link) waitAnswer(offer signal) (signal, error) {
	for time.Now().Unix() < offer.Expires {
		before := time.Now()
		code, e := fetchDiscoveryAnswer(context.WithValue(l.ctx, waitForSignal{}, true), offer.ID)
		if e == nil {
			a, e := decode(code, webrtc.SDPTypeAnswer)
			if e != nil || a.ID != offer.ID || a.Expires != offer.Expires || a.Remote != offer.Remote || !hmac.Equal([]byte(a.Tag), []byte(auth(l.secret, a, offer.Tag))) {
				return signal{}, invalidCode
			}
			return a, nil
		}
		if !errors.Is(e, errDiscoveryPending) {
			return signal{}, e
		}
		if time.Since(before) >= 2500*time.Millisecond {
			continue
		}
		if e = l.wait(150 * time.Millisecond); e != nil {
			return signal{}, e
		}
	}
	return signal{}, errors.New("等待对方上线，自动重试中")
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
	hello := message{Packets: true, Adaptive: true, Assets: true, Parallel: l.upgrade != nil, Diagnose: true, Version: clientVersion, Standby: l.upgrade != nil, EasyTier: l.upgrade != nil, Domains: true, Endpoints: true, Scopes: true, Kind: "hello", ID: m.cfg.Self.ID, Name: m.cfg.Self.Name}
	l.lastPong = time.Now()
	l.send(hello)
	m.mu.Unlock()
	return l.controlLoop(c, true)
}

// Stop and join both workers before changing the control transport. A
// partial services-part batch must never cross the transport boundary.
func (l *link) controlLoop(c channel, first bool) error {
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
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				m.mu.Lock()
				if time.Since(l.lastPong) > 24*time.Second {
					m.mu.Unlock()
					c.Close()
					return
				}
				l.renewPathCertificate(time.Now())
				l.send(l.heartbeat())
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
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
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
		l.packets = v.Packets
		l.assets = v.Assets
		l.adaptive = v.Adaptive && v.Diagnose
		l.shareDiagnostic = v.Diagnose
		l.parallel = v.Parallel && v.EasyTier && l.upgrade != nil
		l.standby = v.Standby && v.EasyTier && l.upgrade != nil
		if l.mux != nil {
			switch {
			case m.engine == nil:
				l.engineState = "本机直连组件未加载，请检查安装包"
			case l.upgrade == nil:
				l.engineState = "本次连接无法继续尝试直连"
			case !v.EasyTier:
				l.engineState = "对端未启用直连组件，请核对版本或安装包"
			default:
				l.engineState = "正在尝试直连"
			}
		} else {
			l.engineState = "已直连"
		}
		if !v.EasyTier {
			l.upgrade = nil
		}
		if l.mux != nil {
			l.diagnostic.Stage = "relay"
			if l.upgrade == nil {
				l.diagnostic.Stage = "unavailable"
			}
		}
		l.scopes = v.Scopes
		l.endpoints = v.Endpoints
		l.domains = v.Endpoints && v.Domains
		if v.ID == m.cfg.Self.ID {
			return errors.New("不能添加本机")
		}
		if l.peerID != v.ID || m.links[v.ID] != l || !validKey(l.secret) {
			return invalidCode
		}
		l.activate()
		return nil
	}
	switch v.Kind {
	case "et-cert-v1":
		return l.acceptPathCertificate(v.Key, time.Now())
	case "ping":
		if l.shareDiagnostic {
			l.remoteReport = nil
			if v.Report != nil && v.Report.valid() {
				d := *v.Report
				l.remoteReport = &d
				l.reportAt = time.Now()
				if d.Want > 2 {
					l.notifyDemand()
				}
			}
		}
		l.send(message{Kind: "pong", Stamp: v.Stamp})
	case "pong":
		l.lastPong = time.Now()
		l.latency = max(1, l.lastPong.UnixMilli()-v.Stamp)
	case "services-part", "services":
		if !l.online || len(l.pendingServices)+len(v.Services) > maxRules {
			return invalidCode
		}
		if v.Kind == "services-part" {
			if !l.endpoints || len(v.Services) == 0 {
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
			valid := (s.Protocol == "" || l.packets && (s.Protocol == "udp" || s.Protocol == "ping")) && (!s.Dynamic || l.domains) && s.valid() && (!s.Endpoint || l.endpoints)
			if s.Group != "" && !validKey(s.Group) {
				return invalidCode
			}
			if s.Site && (!s.Dynamic || s.Protocol != "" || (s.Port != 80 && s.Port != 443)) {
				return invalidCode
			}
			if !valid || (!l.scopes && s.Port == 0) || !validKey(s.ID) || !validName(s.Name) || seen[s.ID] {
				return invalidCode
			}
			seen[s.ID] = true
		}
		l.remote = v.Services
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
		if l.mux == nil {
			l.directMS = l.onlineMS
		}
	}
	if l.peerVersion != "" {
		m.log(l.name(), "对端版本 · LinkX "+l.peerVersion)
	}
	if l.mux != nil {
		m.log(l.name(), "已建立加密中继连接")
	} else {
		m.log(l.name(), "已建立加密直连")
	}
	if l.startData != nil {
		l.startData()
		l.startData = nil
	}
	if l.upgrade != nil && l.mux != nil {
		go l.maintainPath(l.upgrade)
	}
	l.syncGrants(m.snapshot())
}
func (l *link) syncGrants(snap grantSnapshot) { l.publishGrants(snap, false) }
func (l *link) publishGrants(snap grantSnapshot, force bool) {
	if !l.online || l.ctx.Err() != nil {
		return
	}
	var services []service
	next := map[string]*grant{}
	changed := false
	for _, r := range l.m.cfg.Rules {
		if !r.Enabled || (r.Dynamic && !l.domains) || (r.Endpoint && !l.endpoints) || (!l.scopes && r.Port == 0) || !slices.Contains(r.Peers, l.peerID) {
			continue
		}
		t, ok := l.m.target(r, snap)
		if !ok {
			continue
		}
		for _, part := range r.parts() {
			if part.Protocol != "" && !l.packets {
				continue
			}
			g := l.grants[part.ID]
			if g == nil || g.svc != part || g.t != t {
				ctx, cancel := context.WithCancel(l.ctx)
				g = &grant{part, t, ctx, cancel}
				changed = true
			}
			next[part.ID] = g
			svc := part
			if l.endpoints {
				svc.Group, svc.Site = r.ID, r.Website != nil
			} else {
				svc.Domain = ""
			}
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
	if changed || force {
		// Give the receiver a single atomic snapshot even with long DNS names.
		if l.endpoints {
			for len(services) > 16 {
				l.send(message{Kind: "services-part", Services: services[:16]})
				services = services[16:]
			}
		}
		l.send(message{Kind: "services", Services: services})
	}
}
func (l *link) serve(id, request string, c channel) {
	defer c.Close()
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	default:
		return
	}
	l.m.mu.Lock()
	g := l.grants[id]
	active := l.online
	l.m.mu.Unlock()
	if !active || g == nil || g.ctx.Err() != nil {
		return
	}
	lookup := time.Now()
	t, e := g.resolve(request, l.m.loopback)
	l.perf.resolve.record(lookup)
	if e != nil || g.ctx.Err() != nil {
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
	defer l.track(onRelay(c))()
	l.event("对方访问 · " + name)
	c = l.perf.wrap(c, time.Time{})
	if l.assets {
		c = &assetSender{channel: c, saved: &l.saved}
	}
	bridge(g.ctx, c, conn, &l.tx, &l.rx)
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
	defer func() { <-l.slots }()
	began := time.Now()
	reported := false
	defer func() {
		if !reported {
			if ctx.Err() == nil {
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
	if l.mux != nil {
		l.demand(time.Now())
		stream, err := l.openFor(ctx)
		l.perf.open.record(began)
		if err != nil {
			return
		}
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
	} else {
		dc, e := l.pc.CreateDataChannel(label, nil)
		if e != nil {
			return
		}
		defer dc.Close()
		opened := make(chan channel, 1)
		dc.OnOpen(func() { raw, _ := dc.DetachWithDeadline(); opened <- raw })
		select {
		case c = <-opened:
			l.perf.open.record(began)
		case <-ctx.Done():
			return
		case <-time.After(12 * time.Second):
			l.event("访问超时 · " + s.Name)
			return
		}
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
	ready := func() bool {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		var b [8]byte
		n, e := c.Read(b[:])
		if e != nil || n != 1 || b[0] != 1 {
			if e == nil && n == 1 && b[0] == 0 {
				l.perf.failures.Add(1)
				l.report(ctx, s, "unreachable")
				reported = true
			}
			if ctx.Err() == nil {
				l.event("访问失败，请检查共享端服务 · " + s.Name)
			}
			return false
		}
		c.SetReadDeadline(time.Time{})
		l.report(ctx, s, "reachable")
		reported = true
		if conn != nil {
			l.event("本机访问 · " + s.Name)
		}
		return true
	}
	if conn == nil {
		ready()
		return
	}
	defer l.track(onRelay(c))()
	var data channel = l.perf.wrap(c, began)
	if l.assets {
		data = assetReceiver{channel: data, saved: &l.saved}
	}
	bridgeReady(ctx, data, conn, &l.tx, &l.rx, ready)
}
