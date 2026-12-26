package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"linkx.local/direct/internal/netipc"
	"linkx.local/direct/internal/netservice"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Only these fixed, user-facing messages may cross the UI boundary.
type componentIssue string

func (e componentIssue) Error() string { return string(e) }

type route struct {
	link  *link
	svc   service
	scope netipc.Scope
}
type accessView struct {
	Component      string `json:"component"`
	Manage         bool   `json:"manage"`
	ComponentError string `json:"componentError,omitempty"`

	Enabled bool   `json:"enabled"`
	Phase   string `json:"phase"`
	Note    string `json:"note"`
	Count   int    `json:"count"`
}
type routeSession struct {
	addr   netip.AddrPort
	route  route
	cancel context.CancelFunc
}
type network struct {
	packetSessions  map[*routeSession]string
	excluded        map[entryKey]route
	problems        map[entryKey]string
	controlIPs      []netip.Addr
	controlUntil    time.Time
	checkingControl bool
	queries         map[string]time.Time
	activeZones     []string
	failedZones     []string
	sessions        map[*routeSession]struct{}
	wake            chan struct{}
	origins         map[entryKey]route
	aliases         map[string]netip.Addr
	retired         map[string]retiredAlias
	m               *manager
	ctx             context.Context
	cancel          context.CancelFunc
	ln              net.Listener
	token           string
	control         net.Conn
	active          routeTable
	failed          routeTable
	entries         map[entryKey]*localEntry
	checks          map[entryKey]*serviceCheck
	ready           bool
}

type routeTable []route

func (s service) scope() (netipc.Scope, bool) {
	if s.Endpoint {
		return netipc.Scope{}, false
	}
	scope, e := netipc.ParseScope(s.IP, s.Port)
	scope.Protocol = s.Protocol
	return scope, e == nil && scope.IP() == s.IP
}
func (t routeTable) lookup(a netip.AddrPort) route { return t.lookupAt(a, nil) }
func (t routeTable) lookupAt(a netip.AddrPort, local []netip.Prefix) route {
	return t.match(a, local, "")
}
func (t routeTable) match(a netip.AddrPort, local []netip.Prefix, proto string) route {
	for _, r := range t {
		if r.scope.Protocol == proto && r.scope.Accept(a, local) {
			return r
		}
	}
	return route{}
}
func (m *manager) desired(local []netip.Prefix) routeTable {
	var out routeTable
	for i, p := range m.cfg.Peers {
		l := m.links[p.ID]
		if p.Paused || p.NoAccess || l == nil || !l.online || l.ctx.Err() != nil {
			continue
		}
		for _, s := range l.remote {
			if n := m.network; n != nil {
				r, confirmed := n.origins[entryKey{l.peerID, s.ID}]
				if s.wildcard() {
					if confirmed && r.link == l && r.svc == s {
						out = n.expand(out, l, s, local)
					}
					continue
				}
				r.scope.BeforeLocal = i < m.cfg.LocalRank && r.scope.Name == ""
				if confirmed && r.link == l && r.svc == s && len(r.scope.Parts(local)) != 0 && !slices.ContainsFunc(out, func(old route) bool { return old.scope.Covers(r.scope) }) {
					out = append(out, r)
				}
			}
			sc, ok := s.scope()
			sc.BeforeLocal = i < m.cfg.LocalRank
			if !ok || len(sc.Parts(local)) == 0 {
				continue
			}
			if slices.ContainsFunc(out, func(r route) bool { return r.scope.Covers(sc) }) {
				continue
			}
			out = append(out, route{l, s, sc})
		}
	}
	return out
}
func (m *manager) stopNetwork(reason string) {
	if n := m.network; n != nil {
		n.prune(nil, nil)
		n.closeEntries()
		for _, l := range m.links {
			l.health = nil
			l.outbound.retire(true)
			if !l.prewarm.yielded {
				l.prewarm = prewarmState{}
			}
		}
		n.cancel()
		n.ln.Close()
		if n.control != nil {
			n.control.Close()
		}
		m.network = nil
	}
	m.netNote = reason
}
func (m *manager) startNetwork(launch func(string, []string) error) error {
	if m.network != nil {
		return nil
	}
	path, e := os.Executable()
	if e != nil {
		return e
	}
	ln, cert, e := netipc.Listen()
	if e != nil {
		return errors.New("无法创建本机网络组件通道")
	}
	token, e := randomID()
	if e != nil {
		ln.Close()
		return e
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &network{wake: make(chan struct{}, 1), m: m, ctx: ctx, cancel: cancel, ln: ln, token: token, sessions: map[*routeSession]struct{}{}}
	m.network = n
	m.netNote = ""
	go n.accept()
	go func() {
		err := launch(filepath.Join(filepath.Dir(path), "linkx-network"), []string{ln.Addr().String(), cert, token})
		if err != nil {
			var issue componentIssue
			switch {
			case errors.As(err, &issue):
				n.fail(issue.Error())
			case errors.Is(err, netservice.ErrBusy):
				n.fail("网络组件正在被另一个会话使用，请结束该会话后重试。")
			case !canManageComponent:
				n.fail("无法连接 LinkX Network，请使用 Windows 安装包修复网络服务。")
			default:
				n.fail("网络组件未连接。请在设置中检查组件状态并重试。")
			}
		}
	}()
	time.AfterFunc(90*time.Second, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.network == n && !n.ready {
			m.stopNetwork("等待网络组件超时，请检查系统授权后重试。")
		}
	})
	return nil
}
func (n *network) fail(reason string) {
	m := n.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.network == n {
		m.stopNetwork(reason)
	}
}
func (n *network) accept() {
	slots := make(chan struct{}, 128)
	for {
		c, e := n.ln.Accept()
		if e != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); n.handle(c) }()
		default:
			c.Close()
		}
	}
}
func (n *network) handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	msg, e := netipc.Read(c)
	if e != nil || subtle.ConstantTimeCompare([]byte(n.token), []byte(msg.Token)) != 1 {
		return
	}
	c.SetDeadline(time.Time{})
	var local []netip.Prefix
	proto := ""
	if msg.Kind == "udp" || msg.Kind == "localUDP" {
		proto = "udp"
	} else if msg.Kind == "ping" {
		proto = "ping"
	}
	if proto != "" || msg.Kind == "stream" || msg.Kind == "local" {
		local = netipc.LocalNetworks()
	}
	m := n.m
	m.mu.Lock()
	if m.network != n || n.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	if msg.Kind == "control" && n.control == nil {
		n.control = c
		m.mu.Unlock()
		n.update(c)
		return
	}
	if msg.Kind == "lookup" {
		m.mu.Unlock()
		var q netipc.Message
		c.SetDeadline(time.Now().Add(4 * time.Second))
		if q, e = netipc.Read(c); e == nil {
			n.answerName(c, q.Query)
		}
		return
	}
	if (proto == "" && msg.Kind != "stream" && msg.Kind != "local") || len(msg.Addresses) != 1 {
		m.mu.Unlock()
		return
	}
	a := msg.Addresses[0]
	if proto != "" {
		n.handlePacket(c, msg.Kind, proto, a, local)
		return
	}
	r := n.active.lookupAt(a, local)
	wanted := m.desired(local)
	if msg.Kind == "local" && r.link == nil && wanted.lookupAt(a, local).link == nil && n.active.localPort(a, local) && wanted.localPort(a, local) {
		ctx, cancel := context.WithCancel(n.ctx)
		session := &routeSession{a, route{}, cancel}
		n.sessions[session] = struct{}{}
		m.mu.Unlock()
		defer func() { cancel(); m.mu.Lock(); delete(n.sessions, session); m.mu.Unlock() }()
		serveLocalPort(ctx, a, c)
		return
	}
	if msg.Kind != "stream" || r.link == nil || r != wanted.lookupAt(a, local) {
		m.mu.Unlock()
		return
	}
	l := r.link
	if !l.reserve() {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(n.ctx)
	stop := context.AfterFunc(l.ctx, cancel)
	session := &routeSession{a, r, cancel}
	n.sessions[session] = struct{}{}
	m.mu.Unlock()
	defer func() {
		stop()
		cancel()
		m.mu.Lock()
		delete(n.sessions, session)
		m.mu.Unlock()
	}()
	svc := r.svc
	if svc.wildcard() {
		svc.Domain = r.scope.Name
	}
	l.dial(ctx, svc, a, c)
}

// Re-evaluate each open destination, including partial overlaps on a subnet.
func (n *network) prune(next routeTable, local []netip.Prefix) {
	for f := range n.sessions {
		proto := n.packetSessions[f]
		if next.match(f.addr, local, proto) != f.route || (f.route.link == nil && !next.localFor(f.addr, local, proto)) {
			f.cancel()
		}
	}
	n.active = slices.DeleteFunc(n.active, func(r route) bool { return !slices.Contains(next, r) })
}
func (m *manager) refreshRoutes() {
	m.ensureAccess()
	if m.network != nil {
		m.network.pruneEntries()
		m.network.pruneOrigins()
		local := netipc.LocalNetworks()
		m.network.prune(m.desired(local), local)
		select {
		case m.network.wake <- struct{}{}:
		default:
		}
	}
}
func (n *network) update(c net.Conn) {
	m := n.m
	defer n.fail("远程访问已断开，请重试。")
	for {
		m.mu.Lock()
		if m.network != n || n.ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		n.expireNames()
		if m.launch != nil {
			n.syncOriginals()
		}
		local := netipc.LocalNetworks()
		zones := n.zones()
		routes := m.desired(local)
		n.prune(routes, local)
		m.mu.Unlock()
		req := netipc.Message{Kind: "routes", Zones: zones}
		for _, r := range routes {
			req.Scopes = append(req.Scopes, r.scope)
		}
		c.SetDeadline(time.Now().Add(30 * time.Second))
		if netipc.Write(c, req) != nil {
			return
		}
		res, e := netipc.Read(c)
		if e != nil {
			return
		}
		if res.Kind == "failed" {
			n.fail("系统网络配置失败 · " + res.Error)
			return
		}
		if res.Kind != "ready" {
			return
		}
		if !res.Packets && slices.ContainsFunc(routes, func(r route) bool { return r.scope.Protocol != "" }) {
			n.fail("网络组件需要更新，请重新安装新版 LinkX")
			return
		}
		m.mu.Lock()
		if m.network != n {
			m.mu.Unlock()
			return
		}
		local = netipc.LocalNetworks()
		current := m.desired(local)
		var active, failed routeTable
		for _, r := range current {
			if slices.Contains(routes, r) && slices.Contains(res.Scopes, r.scope) {
				active = append(active, r)
			} else if slices.Contains(routes, r) {
				failed = append(failed, r)
			}
		}
		n.prune(active, local)
		n.activeZones = res.Zones
		n.failedZones = nil
		for _, z := range zones {
			if !slices.Contains(res.Zones, z) {
				n.failedZones = append(n.failedZones, z)
			}
		}
		n.active = active
		n.failed = failed
		m.netNote = res.Error
		n.ready = true
		n.prewarm(time.Now())
		m.mu.Unlock()
		select {
		case <-n.ctx.Done():
			return
		case <-n.wake:
		case <-time.After(time.Second):
		}
	}
}
func (m *manager) accessStatus() accessView {
	v := accessView{Component: componentStatus(), Manage: canManageComponent, ComponentError: m.componentError, Enabled: !m.cfg.RemoteOff, Phase: "off", Note: m.netNote}
	if m.managing {
		v.Component = "working"
	}
	if n := m.network; n != nil {
		v.Phase = "starting"
		if n.ready {
			v.Phase = "ready"
			v.Count = len(n.active)
		}
	}
	return v
}
func (m *manager) routeStatus(l *link, s service, local []netip.Prefix, desired routeTable) string {
	if i := m.peer(l.peerID); i < 0 || m.cfg.Peers[i].NoAccess {
		return "paused"
	}
	if s.Endpoint {
		return "endpoint"
	}
	sc, ok := s.scope()
	sc.BeforeLocal = m.peer(l.peerID) < m.cfg.LocalRank
	if !ok || len(sc.Parts(local)) == 0 {
		return "local"
	}
	r := route{l, s, sc}
	if !slices.Contains(desired, r) {
		return "shadowed"
	}
	if n := m.network; n != nil {
		if slices.Contains(n.active, r) {
			return "ready"
		}
		if slices.Contains(n.failed, r) {
			return "failed"
		}
		return "starting"
	}
	return "off"
}
