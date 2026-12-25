package main

import (
	"errors"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"slices"
	"time"
)

func (n *network) confirmWildcard(k entryKey, l *link, s service) error {
	if !s.valid() || !s.wildcard() {
		return errors.New("通配域名无效")
	}
	if n.origins == nil {
		n.origins = make(map[entryKey]route)
	}
	if n.wildBudget("", s) > 512 {
		return errors.New("通配域名映射已满，请稍后重试")
	}
	n.origins[k] = route{link: l, svc: s}
	return nil
}

// Reserve enough room for every confirmed rule that could match a query.
func (n *network) wildBudget(extra string, adding service) int {
	names := map[string]bool{}
	if extra != "" {
		names[extra] = true
	}
	for name := range n.queries {
		names[name] = true
	}
	for _, r := range n.origins {
		if r.scope.Name != "" {
			names[r.scope.Name] = true
		}
	}
	count := 0
	for name := range names {
		if adding.wildcard() && netipc.MatchName(adding.Domain, name) {
			count++
		}
		for _, r := range n.origins {
			if r.svc.wildcard() && netipc.MatchName(r.svc.Domain, name) {
				count++
			}
		}
	}
	return count
}
func (n *network) zones() []string {
	var zones []string
	for _, r := range n.origins {
		if r.svc.wildcard() && n.m.receiving(r.link, r.svc) {
			zones = append(zones, r.svc.Domain)
		}
	}
	slices.Sort(zones)
	return slices.Compact(zones)
}
func (n *network) expand(out routeTable, l *link, s service, local []netip.Prefix) routeTable {
	// Only generate scopes for concrete names requested locally. Exact
	// mappings already accepted for another device also take part in ranking.
	names := make(map[string]bool, len(n.queries))
	for name := range n.queries {
		names[name] = false
	}
	for _, r := range n.origins {
		if r.scope.Name != "" {
			names[r.scope.Name] = true
		}
	}
	for name, exact := range names {
		ip := n.aliases[name]
		if !netipc.MatchName(s.Domain, name) || !netipc.Allowed(ip, local) {
			continue
		}
		sc := netipc.Scope{Protocol: s.Protocol, Original: true, Name: name, Wildcard: !exact, Prefix: netip.PrefixFrom(ip, 32), Port: uint16(s.Port)}
		if !slices.ContainsFunc(out, func(old route) bool { return old.scope.Covers(sc) }) {
			out = append(out, route{l, s, sc})
		}
	}
	return out
}

type retiredAlias struct {
	ip    netip.Addr
	until time.Time
}

func (n *network) expireNames() {
	for name, last := range n.queries {
		if time.Since(last) < 3*time.Minute {
			continue
		}
		used := false
		for f := range n.sessions {
			if f.route.scope.Name == name {
				used = true
				break
			}
		}
		if !used {
			delete(n.queries, name)
		}
	}
	now := time.Now()
	for name, a := range n.retired {
		if !now.Before(a.until) {
			delete(n.retired, name)
		}
	}
	live := map[string]bool{}
	for _, r := range n.origins {
		live[r.scope.Name] = true
	}
	for _, r := range n.active {
		live[r.scope.Name] = true
	}
	for name, ip := range n.aliases {
		if _, queried := n.queries[name]; queried || live[name] {
			continue
		}
		if n.retired == nil {
			n.retired = make(map[string]retiredAlias)
		}
		n.retired[name] = retiredAlias{ip, now.Add(30 * time.Minute)}
		delete(n.aliases, name)
	}
}
func (n *network) answerName(c net.Conn, name string) {
	if !netipc.ValidName(name) {
		return
	}
	m := n.m
	end := time.Now().Add(3 * time.Second)
	c.SetDeadline(end)
	first := true
	for time.Now().Before(end) {
		m.mu.Lock()
		if m.network != n || !n.ready || !slices.ContainsFunc(n.zones(), func(p string) bool { return netipc.MatchName(p, name) }) {
			m.mu.Unlock()
			return
		}
		if first {
			if n.queries == nil {
				n.queries = map[string]time.Time{}
			}
			if _, ok := n.queries[name]; !ok && (len(n.queries) >= 128 || n.wildBudget(name, service{}) > 512) {
				m.mu.Unlock()
				return
			}
			if _, err := n.alias(name, netipc.LocalNetworks()); err != nil {
				m.mu.Unlock()
				return
			}
			n.queries[name] = time.Now()
			select {
			case n.wake <- struct{}{}:
			default:
			}
			first = false
		}
		for _, r := range n.active {
			if r.scope.Name == name && n.m.receiving(r.link, r.svc) {
				ip := r.scope.Prefix.Addr()
				m.mu.Unlock()
				_ = netipc.Write(c, netipc.Message{Kind: "answer", Addresses: []netip.AddrPort{netip.AddrPortFrom(ip, 0)}})
				return
			}
		}
		m.mu.Unlock()
		select {
		case <-n.ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}
