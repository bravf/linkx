package main

import (
	"errors"
	"fmt"
	"linkx.local/direct/internal/netipc"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Explicit endpoints are always a single numeric destination per grant. They never
// authorize an entire public IP. Remote access is controlled by the receiver.
func fixedAddress(host string, port int) (netip.AddrPort, bool) {
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || port < 1 || port > 65535 {
		return netip.AddrPort{}, false
	}
	if ip.IsLoopback() {
		if ip != netip.MustParseAddr("127.0.0.1") && ip != netip.IPv6Loopback() {
			return netip.AddrPort{}, false
		}
	} else if !ip.IsGlobalUnicast() || linkxSource(ip) || ip.Is4() && (ip.As4()[0] == 0 || ip.As4()[0] >= 240 || netip.MustParsePrefix("198.18.0.0/15").Contains(ip)) {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, uint16(port)), true
}

var hostLabel = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func validDomain(name string) bool {
	if len(name) > 253 || !strings.ContainsAny(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if !hostLabel.MatchString(part) {
			return false
		}
	}
	return true
}
func (s service) valid() bool {
	if s.Protocol != "" && s.Protocol != "udp" && s.Protocol != "ping" && s.Protocol != "both" {
		return false
	}
	if s.Protocol == "ping" && (s.Endpoint || s.Port != 0 || s.Domain != "") {
		return false
	}
	if s.Protocol != "" && s.Endpoint {
		if ip, e := netip.ParseAddr(s.IP); e == nil && ip.IsLoopback() {
			return false
		}
	}
	if s.Dynamic {
		return s.Endpoint && s.IP == "" && s.Port >= 1 && s.Port <= 65535 && netipc.ValidPattern(s.Domain)
	}
	if s.Domain != "" && (s.Port == 0 || !validDomain(s.Domain)) {
		return false
	}
	if !s.Endpoint {
		_, ok := s.scope()
		return ok
	}
	a, ok := fixedAddress(s.IP, s.Port)
	return ok && a.Addr().String() == s.IP
}

// The original v4 stamp covers every interface. For a single IP, bind to
// the source chosen by the OS for this destination. Unrelated VPN adapters
// can change without moving the grant to a different network.
func selectedSource(a netip.AddrPort, nets []binding, endpoint bool) (binding, error) {
	ip := a.Addr()
	if endpoint {
		if _, ok := fixedAddress(ip.String(), int(a.Port())); !ok {
			return binding{}, errors.New("无效的服务地址或端口")
		}
		if ip.IsLoopback() {
			return binding{Prefix: netip.PrefixFrom(ip, ip.BitLen())}, nil
		}
		if ip.IsPrivate() && ip.Is4() && !usableHost(ip, nets) && !slices.ContainsFunc(nets, func(b binding) bool { return b.Addr() == ip }) {
			return binding{}, errors.New("不能共享网络或广播地址")
		}
	} else if !usableHost(ip, nets) {
		return binding{}, errors.New("目标不是可用的私有主机")
	}
	family := "udp4"
	if ip.Is6() {
		family = "udp6"
	}
	// No packets are sent. Query only the OS routing decision.
	sock, err := net.DialUDP(family, nil, net.UDPAddrFromAddrPort(a))
	if err != nil {
		return binding{}, errors.New("当前网络没有可用路由")
	}
	src := sock.LocalAddr().(*net.UDPAddr).AddrPort().Addr().WithZone("")
	sock.Close()
	for _, b := range nets {
		if b.Addr() == src && !linkxSource(src) {
			return b, nil
		}
	}
	return binding{}, errors.New("无法确认出口网卡，请检查网络和 VPN")
}

func sourceStamp(b binding) string { return fmt.Sprintf("route1:%d:%s", b.index, b.Prefix) }
func bindDestination(s service, nets []binding) (target, error) {
	ip, e := netip.ParseAddr(s.IP)
	if e != nil || !s.valid() {
		return target{}, errors.New("目标地址或端口无效")
	}
	a := netip.AddrPortFrom(ip, uint16(max(1, s.Port)))
	b, e := selectedSource(a, nets, s.Endpoint)
	if e != nil {
		return target{}, e
	}
	return target{source: b.Prefix, iface: b.index, stamp: sourceStamp(b), endpoint: s.Endpoint}, nil
}

func (m *manager) upgradeBindings() {
	if m.loopback || len(m.cfg.Rules) == 0 {
		return
	}
	nets := currentBindings()
	old := networkStamp(nets)
	// Only reinterpret rules whose original authorization is still valid.
	// Keep the previous binding on disk until the next explicit settings save.
	for i, r := range m.cfg.Rules {
		if old == "" || r.Network != old || r.Endpoint || strings.Contains(r.IP, "/") {
			continue
		}
		if t, err := bindDestination(r.service, nets); err == nil {
			m.cfg.Rules[i].Network = t.stamp
		}
	}
}

func ruleFor(q input) (rule, error) {
	s := service{ID: q.ID, Name: q.Name, Port: q.Port}
	if q.Kind == "website" {
		return websiteRule(q)
	}
	if q.Website != nil {
		return rule{}, errors.New("网站选项只能用于网站共享")
	}
	if q.Kind == "domain" {
		s.Endpoint = true
		s.Dynamic = true
		s.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Domain), "."))
		if q.IP != "" || !s.valid() {
			return rule{}, errors.New("请输入完整公网域名或子域名通配符，例如 *.example.com，并指定端口")
		}
		return rule{service: s, Peers: slices.Clone(q.Peers), Enabled: !q.Draft, Network: dnsGrant}, nil
	}
	if q.Kind == "endpoint" {
		host := strings.TrimSpace(q.IP)
		if strings.EqualFold(host, "localhost") {
			host = "127.0.0.1"
		}
		a, ok := fixedAddress(host, q.Port)
		if !ok {
			return rule{}, errors.New("请填写单个 IPv4、IPv6 或 localhost 和有效端口")
		}
		s.IP = a.Addr().String()
		s.Endpoint = true
	} else {
		sc, e := parseShare(q.Kind, q.IP, q.Port)
		if e != nil {
			return rule{}, e
		}
		s.IP = sc.IP()
	}
	if q.Domain != "" {
		if s.Port == 0 || !validDomain(q.Domain) {
			return rule{}, errors.New("请输入有效域名")
		}
		s.Domain = strings.ToLower(q.Domain)
	}
	r := rule{service: s, Peers: slices.Clone(q.Peers), Enabled: !q.Draft}
	nets := currentBindings()
	if q.Kind == "service" && s.Port > 0 && slices.ContainsFunc(nets, func(b binding) bool { return b.Addr().String() == s.IP }) {
		s.Endpoint = true
		r.service = s
	}
	if !s.Endpoint && !strings.Contains(s.IP, "/") && !usableHost(netip.MustParseAddr(s.IP), nets) {
		return rule{}, errors.New("请指定可用主机地址，本机服务请指定端口")
	}
	if q.Draft {
		return r, nil
	}
	if strings.Contains(s.IP, "/") {
		r.Network = networkStamp(nets)
		if r.Network == "" {
			return rule{}, errors.New("无法确认当前网络")
		}
	} else {
		t, e := bindDestination(s, nets)
		if e != nil {
			return rule{}, e
		}
		r.Network = t.stamp
	}
	return r, nil
}
