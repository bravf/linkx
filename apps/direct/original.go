package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"linkx.local/direct/internal/netipc"
)

// Keep each mapping bound to the current authenticated link and exact grant.
func (n *network) pruneOrigins() {
	for k, r := range n.origins {
		if !n.m.receiving(r.link, r.svc) {
			delete(n.origins, k)
		}
	}
}
func (n *network) alias(name string, local []netip.Prefix) (netip.Addr, error) {
	used := map[netip.Addr]bool{}
	for _, r := range n.origins {
		if r.scope.Name == name {
			return r.scope.Prefix.Addr(), nil
		}
		if r.scope.Name != "" {
			used[r.scope.Prefix.Addr()] = true
		}
	}
	// Keep cached DNS answers bound to their old name well beyond the 10s TTL.
	if a, ok := n.retired[name]; ok && netipc.Allowed(a.ip, local) {
		delete(n.retired, name)
		n.aliases[name] = a.ip
		return a.ip, nil
	}
	for _, a := range n.retired {
		used[a.ip] = true
	}
	if ip := n.aliases[name]; ip.IsValid() {
		return ip, nil
	}
	for _, ip := range n.aliases {
		used[ip] = true
	}
	h := sha256.Sum256([]byte(name))
	start := int(binary.BigEndian.Uint16(h[:2]))
	const count = 254 * 253
	for i := 0; i < count; i++ {
		v := (start + i) % count
		ip := netip.AddrFrom4([4]byte{198, 19, byte(1 + v/253), byte(2 + v%253)})
		if !used[ip] && netipc.Allowed(ip, local) {
			if n.aliases == nil {
				n.aliases = map[string]netip.Addr{}
			}
			n.aliases[name] = ip
			return ip, nil
		}
	}
	return netip.Addr{}, errors.New("找不到与本机网络兼容的域名地址，请使用独立入口")
}

const originLimit = "已达到 64 个原地址接入上限，可调整设备顺序或暂停其他接入"

func (m *manager) setOriginal(q input, l *link, s service) error {
	n := m.network
	k := entryKey{l.peerID, s.ID}
	if !q.Enabled {
		delete(n.origins, k)
		if e := n.entries[k]; e != nil && e.original {
			n.dropEntry(k)
		}
		return nil
	}
	if q.IP != s.IP || q.Port != s.Port || q.Domain != s.Domain || q.Name != s.Name || s.Port <= 0 || !s.valid() {
		return errors.New("共享内容已变化，请重新核对设备和地址")
	}
	if !s.Endpoint && s.Domain == "" {
		return errors.New("该服务已经使用原地址模式")
	}
	if n.entries[k] != nil {
		return errors.New("请先关闭独立入口")
	}
	if _, ok := n.origins[k]; ok {
		return nil
	}
	ip, _ := netip.ParseAddr(s.IP)
	// Capacity belongs to the highest-ranked eligible devices, independent
	// of connection order. Commit the eviction only after admission succeeds.
	var victim entryKey
	if len(n.origins) >= 64 && (s.Domain != "" || !ip.IsLoopback()) {
		rank := m.peer(l.peerID)
		for i := len(m.cfg.Peers) - 1; i > rank && victim.id == ""; i-- {
			id := m.cfg.Peers[i].ID
			old := m.links[id]
			if old == nil {
				continue
			}
			for j := len(old.remote) - 1; j >= 0; j-- {
				key := entryKey{id, old.remote[j].ID}
				if _, ok := n.origins[key]; ok {
					victim = key
					break
				}
			}
		}
		if victim.id == "" {
			return errors.New(originLimit)
		}
		defer func() {
			if _, ok := n.origins[k]; ok {
				delete(n.origins, victim)
				if n.problems != nil {
					n.problems[victim] = originLimit
				}
			}
		}()
	}
	if s.wildcard() {
		return n.confirmWildcard(k, l, s)
	}
	name := strings.ToLower(s.Domain)
	local := netipc.LocalNetworks()
	if name != "" {
		if !netipc.ValidName(name) {
			return errors.New("请使用完整的服务域名，不支持本机保留名称")
		}
		for _, r := range n.origins {
			if r.scope.Name == name && r.link == l && r.svc.Port == s.Port && r.svc.Protocol == s.Protocol {
				return errors.New("此域名已有接入，请先关闭原接入")
			}
		}
		var err error
		if n.wildBudget(name, service{}) > 512 {
			return errors.New("通配域名映射已满，请稍后重试")
		}
		ip, err = n.alias(name, local)
		if err != nil {
			return err
		}
	} else if ip.IsLoopback() {
		return n.listenEntry(k, l, s, netip.AddrPortFrom(ip, uint16(s.Port)), true)
	}
	sc := netipc.Scope{Protocol: s.Protocol, Prefix: netip.PrefixFrom(ip, ip.BitLen()), Port: uint16(s.Port), Original: true, Name: name}
	sc.BeforeLocal = m.peer(l.peerID) < m.cfg.LocalRank && name == ""
	if !sc.Valid() || len(sc.Parts(local)) == 0 {
		return errors.New("地址由本机网络使用或已保留，请使用独立入口")
	}
	if r := m.desired(local).match(netip.AddrPortFrom(ip, sc.Port), local, s.Protocol); r.link == l {
		return errors.New("已有规则接入此地址和端口，请使用独立入口")
	}
	if n.origins == nil {
		n.origins = make(map[entryKey]route)
	}
	n.origins[k] = route{l, s, sc}
	return nil
}

// Do not let an exact public-IP route displace discovery or the relay.
// Run the resolver outside the manager lock. Domain mappings use a separate
// virtual address and never route the original public IP.
func protectControl(q input) error {
	if q.Action != "original" || !q.Enabled || q.Domain != "" {
		return nil
	}
	ip, e := netip.ParseAddr(q.IP)
	if e != nil || ip.IsPrivate() || ip.IsLoopback() {
		return nil
	}
	ips, e := controlAddresses(context.Background())
	if e != nil {
		return e
	}
	for _, addr := range ips {
		if addr.Unmap() == ip {
			return errors.New("此 IP 同时用于 LinkX 发现或中继，请使用域名或独立入口")
		}
	}
	return nil
}
func controlAddresses(parent context.Context) ([]netip.Addr, error) {
	u, e := url.Parse(discoveryAPI)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil || len(ips) == 0 {
		return nil, errors.New("暂时无法核对发现服务地址，稍后自动重试")
	}
	return ips, nil
}
