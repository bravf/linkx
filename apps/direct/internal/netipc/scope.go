package netipc

import (
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// A zero port denotes every TCP port, only on an explicitly selected IP or subnet.
type Scope struct {
	Protocol    string `json:"proto,omitempty"`
	BeforeLocal bool   `json:"b,omitempty"` // Set only by the receiving client.
	Wildcard    bool   `json:"w,omitempty"`
	// Original is local IPC only, bound to an authenticated service grant.
	Original bool         `json:"o,omitempty"`
	Name     string       `json:"n,omitempty"`
	Prefix   netip.Prefix `json:"p"`
	Port     uint16       `json:"t,omitempty"`
}

var blocks = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16")}

func (s Scope) Valid() bool {
	p := s.Prefix
	if s.Protocol != "" && s.Protocol != "udp" && !(s.Protocol == "ping" && !s.Original && s.Port == 0) {
		return false
	}
	if (s.BeforeLocal && s.Name != "") || (s.Wildcard && s.Name == "") {
		return false
	}
	if s.Original {
		ip := p.Addr()
		if !p.IsValid() || p.Bits() != ip.BitLen() || s.Port == 0 || ip.Is4In6() || !ip.IsGlobalUnicast() {
			return false
		}
		if s.Name != "" {
			return ValidName(s.Name) && Alias(ip)
		}
		if ip.Is4() {
			v := ip.As4()
			return v[0] != 0 && v[0] < 240 && !(v[0] == 198 && (v[1] == 18 || v[1] == 19))
		}
		return !Source6Range.Contains(ip)
	}
	if s.Name != "" || !p.IsValid() || !p.Addr().Is4() || p.Masked() != p || (s.Port != 0 && p.Bits() != 32) {
		return false
	}
	for _, b := range blocks {
		if b.Contains(p.Addr()) && b.Bits() <= p.Bits() {
			return true
		}
	}
	return false
}

var Source6Range = netip.MustParsePrefix("fd72:6c78:7074:1::/112")

func Source6(source netip.Addr) netip.Addr {
	b := Source6Range.Addr().As16()
	b[14] = source.As4()[2]
	b[15] = 1
	return netip.AddrFrom16(b)
}
func Alias(ip netip.Addr) bool {
	if !ip.Is4() {
		return false
	}
	b := ip.As4()
	return b[0] == 198 && b[1] == 19 && b[2] > 0 && b[2] < 255 && b[3] >= 2 && b[3] <= 254
}

var dnsLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func ValidName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") || name == "linkx.mushayu.com" || name == "stun.cloudflare.com" || strings.HasSuffix(name, ".localhost") || strings.HasSuffix(name, ".arpa") {
		return false
	}
	parts := strings.Split(name, ".")
	for _, part := range parts {
		if !dnsLabel.MatchString(part) {
			return false
		}
	}
	last := parts[len(parts)-1]
	return last[0] >= 'a' && last[0] <= 'z'
}
func (s Scope) IP() string {
	if s.Prefix.Bits() == 32 {
		return s.Prefix.Addr().String()
	}
	return s.Prefix.String()
}
func (s Scope) Matches(a netip.AddrPort) bool {
	return a.Port() != 0 && (s.Port == 0 || s.Port == a.Port()) && s.Prefix.Contains(a.Addr())
}
func (s Scope) Covers(o Scope) bool {
	return s.Protocol == o.Protocol && s.Prefix.Bits() <= o.Prefix.Bits() && s.Prefix.Contains(o.Prefix.Addr()) && (s.Port == 0 || s.Port == o.Port)
}
func ParseScope(text string, port int) (Scope, error) {
	bad := errors.New("请输入私有 IPv4、规范网段或末尾通配符，如 192.168.0.*")
	if port < 0 || port > 65535 {
		return Scope{}, bad
	}
	text = strings.TrimSpace(text)
	if strings.Contains(text, "*") {
		parts := strings.Split(text, ".")
		if len(parts) != 4 {
			return Scope{}, bad
		}
		n := 0
		for i, v := range parts {
			if v == "*" {
				parts[i] = "0"
				n++
			} else if n != 0 {
				return Scope{}, bad
			}
		}
		text = strings.Join(parts, ".") + "/" + strconv.Itoa(32-8*n)
	}
	if !strings.Contains(text, "/") {
		text += "/32"
	}
	p, err := netip.ParsePrefix(text)
	if err != nil {
		return Scope{}, bad
	}
	if p.Masked() != p {
		return Scope{}, errors.New("网段请从网络地址开始，如 " + p.Masked().String())
	}
	s := Scope{Prefix: p, Port: uint16(port)}
	if !s.Valid() {
		return Scope{}, bad
	}
	return s, nil
}

// Subtract directly connected networks before installing routes. Never enumerate hosts.
func Outside(p netip.Prefix, local []netip.Prefix) []netip.Prefix {
	if p.Bits() == p.Addr().BitLen() {
		for _, l := range local {
			if l.Contains(p.Addr()) {
				return nil
			}
		}
		return []netip.Prefix{p}
	}
	for _, l := range local {
		if !p.Overlaps(l) {
			continue
		}
		if l.Bits() <= p.Bits() {
			return nil
		}
		ip := p.Addr().As4()
		ip[p.Bits()/8] |= 1 << (7 - p.Bits()%8)
		return append(Outside(netip.PrefixFrom(p.Addr(), p.Bits()+1), local), Outside(netip.PrefixFrom(netip.AddrFrom4(ip), p.Bits()+1), local)...)
	}
	return []netip.Prefix{p}
}

// Never displace the computer's own addresses, protected gateways or
// pre-existing single-host routes. The default route isn't a local match.
func (s Scope) Accept(a netip.AddrPort, local []netip.Prefix) bool {
	if !s.Matches(a) || !Allowed(a.Addr(), nil) {
		return false
	}
	for _, p := range local {
		if p.Contains(a.Addr()) && (!s.BeforeLocal || p.Bits() == p.Addr().BitLen()) {
			return false
		}
	}
	return true
}
func (s Scope) Parts(local []netip.Prefix) []netip.Prefix {
	if !s.BeforeLocal {
		return Outside(s.Prefix, local)
	}
	var protected []netip.Prefix
	for _, p := range local {
		if p.Bits() == p.Addr().BitLen() {
			protected = append(protected, p)
		}
	}
	parts := Outside(s.Prefix, protected)
	// A remote subnet must have more specific routes than overlapping LANs.
	for _, p := range local {
		if !s.Prefix.Addr().Is4() || !p.Addr().Is4() || p.Bits() >= 32 || !p.Overlaps(s.Prefix) {
			continue
		}
		var next []netip.Prefix
		for _, v := range parts {
			if !v.Overlaps(p) || v.Bits() > p.Bits() {
				next = append(next, v)
				continue
			}
			next = append(next, Outside(v, []netip.Prefix{p})...)
			b := p.Masked().Addr().As4()
			k := p.Bits()
			next = append(next, netip.PrefixFrom(netip.AddrFrom4(b), k+1))
			b[k/8] |= 1 << (7 - k%8)
			next = append(next, netip.PrefixFrom(netip.AddrFrom4(b), k+1))
		}
		parts = next
	}
	return parts
}
