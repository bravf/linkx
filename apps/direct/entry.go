package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Entries are scoped to the connected peer and service. The destination comes
// from the authenticated grant, never from bytes written to the listener.
type entryKey struct{ peer, id string }
type localEntry struct {
	original bool
	l        *link
	svc      service
	ln       net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
}
type serviceCheck struct {
	l      *link
	svc    service
	cancel context.CancelFunc
}

type checkResult struct {
	state string
	at    int64
}

func (m *manager) receiving(l *link, s service) bool {
	i := m.peer(l.peerID)
	return i >= 0 && !m.cfg.Peers[i].NoAccess && !m.cfg.Peers[i].Paused && m.links[l.peerID] == l && l.online && l.ctx.Err() == nil && slices.Contains(l.remote, s)
}
func (n *network) dropEntry(k entryKey) {
	if e := n.entries[k]; e != nil {
		delete(n.entries, k)
		e.cancel()
		e.ln.Close()
	}
}
func (n *network) finishCheck(k entryKey, c *serviceCheck) {
	if n.checks[k] != c {
		return
	}
	delete(n.checks, k)
	c.cancel()
	if !n.m.receiving(c.l, c.svc) {
		delete(c.l.health, c.svc)
	} else if c.l.health[c.svc].state == "checking" {
		c.l.setCheck(c.svc, "interrupted")
	}
}
func (n *network) closeEntries() {
	for k, c := range n.checks {
		n.finishCheck(k, c)
	}
	for k := range n.entries {
		n.dropEntry(k)
	}
}
func (n *network) pruneEntries() {
	for k, c := range n.checks {
		if !n.m.receiving(c.l, c.svc) {
			n.finishCheck(k, c)
		}
	}
	for _, l := range n.m.links {
		for s := range l.health {
			if !n.m.receiving(l, s) {
				delete(l.health, s)
			}
		}
	}
	for k, e := range n.entries {
		if !n.m.receiving(e.l, e.svc) {
			n.dropEntry(k)
		}
	}
}
func (m *manager) describeResource(l *link, r *resource, desired routeTable) {
	if n := m.network; n != nil && n.ready && m.receiving(l, r.service) {
		key := entryKey{l.peerID, r.ID}
		r.Issue = n.problems[key]
		switch r.Issue {
		case checkingAddress:
			r.IssueKind = "starting"
		case otherPeerFirst:
			r.IssueKind = "shadowed"
		}
		if _, ok := n.excluded[key]; ok {
			r.IssueKind = "paused"
			r.Issue = "本次连接已暂停原地址接入"
		}
		if e := n.entries[entryKey{l.peerID, r.ID}]; e != nil && e.l == l && e.svc == r.service {
			if e.original {
				r.Original = "ready"
				r.OriginalIP = r.IP
			} else {
				r.Entry = e.ln.Addr().(*net.TCPAddr).Port
			}
		}
		if o, ok := n.origins[entryKey{l.peerID, r.ID}]; ok && o.link == l && o.svc == r.service {
			if o.svc.wildcard() {
				r.Original = "starting"
				if slices.Contains(n.activeZones, o.svc.Domain) {
					r.Original = "ready"
					// Zone installation is shared. Only the first matching source
					// for the same protocol and port can own the whole suffix.
					for _, p := range m.cfg.Peers {
						if p.ID == l.peerID {
							break
						}
						for _, other := range n.origins {
							if other.link.peerID != p.ID || !other.svc.wildcard() || other.svc.Protocol != o.svc.Protocol || other.svc.Port != o.svc.Port || !m.receiving(other.link, other.svc) {
								continue
							}
							if strings.HasSuffix(o.svc.Domain, strings.TrimPrefix(other.svc.Domain, "*")) {
								r.Original = "conflict"
								r.Source = p.Name
								return
							}
						}
					}
				} else if slices.Contains(n.failedZones, o.svc.Domain) {
					r.Original = "failed"
				}
				return
			}
			o.scope.BeforeLocal = n.m.peer(l.peerID) < n.m.cfg.LocalRank && o.scope.Name == ""
			r.OriginalIP = o.scope.Prefix.Addr().String()
			switch {
			case slices.Contains(n.active, o):
				r.Original = "ready"
			case slices.Contains(n.failed, o):
				r.Original = "failed"
			case !slices.Contains(desired, o):
				r.Original = "conflict"
			default:
				r.Original = "starting"
			}
		}
		if h, ok := l.health[r.service]; ok && time.Now().Unix()-h.at < 120 {
			r.Health = h.state
			r.Checked = h.at
		}
	}
}
func (m *manager) serviceAction(q input) error {
	n, l := m.network, m.links[q.Peer]
	if n == nil || !n.ready || l == nil {
		return errors.New("请确认设备在线并开启远程访问")
	}
	k := entryKey{q.Peer, q.ID}
	if q.Action == "entry" && !q.Enabled {
		if e := n.entries[k]; e != nil && !e.original {
			n.dropEntry(k)
		}
		return nil
	}
	i := slices.IndexFunc(l.remote, func(s service) bool { return s.ID == q.ID })
	if i < 0 || !m.receiving(l, l.remote[i]) {
		return errors.New("服务不可用或已暂停接收")
	}
	s := l.remote[i]
	if s.Port == 0 {
		return errors.New("请先让共享端单独授权这项 TCP 服务")
	}
	if q.Action == "original" {
		if err := m.setOriginal(q, l, s); err != nil {
			return err
		}
		if !q.Enabled {
			if n.excluded == nil {
				n.excluded = map[entryKey]route{}
			}
			n.excluded[k] = route{link: l, svc: s}
		} else {
			delete(n.excluded, k)
			delete(n.problems, k)
		}
		m.refreshRoutes()
		return nil
	}
	if s.Protocol != "" {
		return errors.New("数据报服务使用原地址接入，不支持 TCP 检测和独立入口")
	}
	if s.wildcard() {
		return errors.New("请先接入通配域名，再使用具体的子域名访问")
	}
	if q.Action == "check" {
		if n.checks[k] != nil {
			return nil
		}
		select {
		case l.slots <- struct{}{}:
		default:
			return errors.New("连接繁忙，请稍后重试")
		}
		l.setCheck(s, "checking")
		ctx, cancel := context.WithTimeout(n.ctx, 25*time.Second)
		if n.checks == nil {
			n.checks = make(map[entryKey]*serviceCheck)
		}
		c := &serviceCheck{l, s, cancel}
		n.checks[k] = c
		// Clean up even if the transport is still waiting on its own deadline.
		context.AfterFunc(ctx, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			n.finishCheck(k, c)
		})
		stop := context.AfterFunc(l.ctx, cancel)
		go func() {
			defer cancel()
			defer stop()
			l.dial(ctx, s, netip.AddrPort{}, nil)
		}()
		return nil
	}
	if _, ok := n.origins[k]; ok {
		return errors.New("请先关闭原地址接入")
	}
	return n.listenEntry(k, l, s, netip.MustParseAddrPort("127.0.0.1:0"), false)
}
func (n *network) listenEntry(k entryKey, l *link, s service, addr netip.AddrPort, original bool) error {
	if n.entries == nil {
		n.entries = make(map[entryKey]*localEntry)
	}
	if n.entries[k] != nil {
		return nil
	}
	if len(n.entries) >= 64 {
		return errors.New("独立入口已达上限，请关闭不需要的入口")
	}
	family := "tcp4"
	if addr.Addr().Is6() {
		family = "tcp6"
	}
	ln, err := net.Listen(family, addr.String())
	if err != nil && original {
		return errors.New("本机原端口已占用或不可用，请使用独立入口")
	}
	if err != nil {
		return errors.New("本机入口创建失败，请重试")
	}
	ctx, cancel := context.WithCancel(n.ctx)
	e := &localEntry{original, l, s, ln, ctx, cancel}
	n.entries[k] = e
	go n.acceptEntry(k, e)
	return nil
}
func (n *network) acceptEntry(k entryKey, e *localEntry) {
	m := n.m
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if n.entries[k] == e {
			n.dropEntry(k)
		}
	}()
	for {
		c, err := e.ln.Accept()
		if err != nil {
			return
		}
		m.mu.Lock()
		if m.network != n || n.entries[k] != e || !m.receiving(e.l, e.svc) {
			m.mu.Unlock()
			c.Close()
			return
		}
		select {
		case e.l.slots <- struct{}{}:
			go e.l.dial(e.ctx, e.svc, netip.AddrPort{}, c)
		default:
			c.Close()
		}
		m.mu.Unlock()
	}
}
func (l *link) setCheck(s service, state string) {
	if l.health == nil {
		l.health = make(map[service]checkResult)
	}
	l.health[s] = checkResult{state, time.Now().Unix()}
}
func (l *link) report(ctx context.Context, s service, state string) {
	if s.Port == 0 {
		return
	}
	m := l.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.network != nil && ctx.Err() == nil && m.receiving(l, s) {
		l.setCheck(s, state)
	}
}
