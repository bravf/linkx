package main

import (
	"net/netip"
	"time"
)

const (
	checkingAddress = "正在核对发现服务地址"
	otherPeerFirst  = "另一台设备优先使用此端口"
)

// Called under the manager lock. Do not ask a share-only computer for
// administrator access. Cancellation suppresses retries until an explicit
// retry or the next client session.
func (m *manager) ensureAccess() {
	if m.stopped || m.managing || m.launch == nil || m.cfg.RemoteOff || m.network != nil || m.netNote != "" {
		return
	}
	for _, p := range m.cfg.Peers {
		l := m.links[p.ID]
		if l == nil || !l.online || l.ctx.Err() != nil || p.NoAccess || p.Paused || len(l.remote) == 0 {
			continue
		}
		if err := m.startNetwork(m.launch); err != nil {
			m.netNote = err.Error()
		}
		return
	}
}

// A single lookup protects the control plane for all numeric public grants.
// Never block other grants, revocations or the UI on name resolution.
func (n *network) publicIssue(ip netip.Addr, existing bool) string {
	if !time.Now().Before(n.controlUntil) {
		if !n.checkingControl {
			n.checkingControl = true
			go func() {
				ips, err := controlAddresses(n.ctx)
				n.m.mu.Lock()
				defer n.m.mu.Unlock()
				if n.m.network != n {
					return
				}
				n.checkingControl = false
				n.controlIPs = ips
				retry := time.Minute
				if err != nil {
					retry = 10 * time.Second
				}
				n.controlUntil = time.Now().Add(retry)
				select {
				case n.wake <- struct{}{}:
				default:
				}
			}()
		}
		// Preserve existing checked routes during a background refresh only.
		if !existing || len(n.controlIPs) == 0 {
			return checkingAddress
		}
	}
	if len(n.controlIPs) == 0 {
		return "暂时无法核对发现服务地址，稍后自动重试"
	}
	for _, a := range n.controlIPs {
		if a.Unmap() == ip {
			return "该地址用于 LinkX 发现或中继，请使用独立入口"
		}
	}
	return ""
}

func (n *network) syncOriginals() {
	m := n.m
	n.pruneEntries()
	n.pruneOrigins()
	n.problems = map[entryKey]string{}
	for k, r := range n.excluded {
		if !m.receiving(r.link, r.svc) {
			delete(n.excluded, k)
		}
	}
	loops := map[netip.AddrPort]entryKey{}
	for _, p := range m.cfg.Peers {
		l := m.links[p.ID]
		if l == nil || p.Paused || p.NoAccess || !l.online || l.ctx.Err() != nil {
			continue
		}
		for _, s := range l.remote {
			if !s.Endpoint && s.Domain == "" {
				continue
			}
			k := entryKey{p.ID, s.ID}
			if _, off := n.excluded[k]; off {
				continue
			}
			if e := n.entries[k]; e != nil && !e.original {
				continue
			}
			if s.Domain == "" {
				dst, ok := fixedAddress(s.IP, s.Port)
				if !ok {
					continue
				}
				if dst.Addr().IsLoopback() {
					if _, taken := loops[dst]; taken {
						n.problems[k] = otherPeerFirst
						continue
					}
					loops[dst] = k
					for old, e := range n.entries {
						if old != k && e.original && e.svc.IP == s.IP && e.svc.Port == s.Port {
							n.dropEntry(old)
						}
					}
					if n.entries[k] != nil {
						continue
					}
				} else if !dst.Addr().IsPrivate() {
					_, existing := n.origins[k]
					if issue := n.publicIssue(dst.Addr(), existing); issue != "" {
						delete(n.origins, k)
						n.problems[k] = issue
						continue
					}
				}
			}
			if _, ok := n.origins[k]; ok {
				continue
			}
			q := input{Enabled: true, IP: s.IP, Port: s.Port, Domain: s.Domain, Name: s.Name}
			if err := m.setOriginal(q, l, s); err != nil {
				n.problems[k] = err.Error()
			}
		}
	}
}
